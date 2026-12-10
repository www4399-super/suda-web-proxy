//go:build desktop

package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/gofrs/flock"
)

//go:embed desktop-assets/SudaUiSans.otf
var desktopFont []byte

const desktopTitle = "苏大 SD AI 反代"
const desktopTimeout = 5 * time.Minute

type desktopTheme struct{ fyne.Theme }

var uiFont = fyne.NewStaticResource("SudaUiSans.otf", desktopFont)

func (desktopTheme) Font(fyne.TextStyle) fyne.Resource { return uiFont }

func (t desktopTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	if name == theme.ColorNamePrimary {
		if variant == theme.VariantDark {
			return color.NRGBA{R: 77, G: 198, B: 165, A: 255}
		}
		return color.NRGBA{R: 0, G: 107, B: 83, A: 255}
	}
	return t.Theme.Color(name, variant)
}

type desktopService struct {
	server  *http.Server
	gateway *gateway
	address string
	errors  chan error
}

func startDesktopService(manager *managedAuth, port int) (*desktopService, error) {
	address := fmt.Sprintf("127.0.0.1:%d", port)
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		return nil, err
	}
	handler := newHandler(upstreamClient(desktopTimeout), endpoint)
	handler.manager = manager
	actual := listener.Addr().String()
	service := &desktopService{server: localServer(actual, handler, desktopTimeout), gateway: handler, address: "http://" + actual, errors: make(chan error, 1)}
	go func() {
		if err := service.server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			service.errors <- err
		}
	}()
	return service, nil
}

func desktopDirectory() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" && os.Getenv("LOCALAPPDATA") != "" {
		dir = os.Getenv("LOCALAPPDATA")
	}
	return filepath.Join(dir, "suda-web-proxy"), nil
}

type desktopPanel struct {
	app                  fyne.App
	window               fyne.Window
	manager              *managedAuth
	service              *desktopService
	agentKey, managerKey string

	port        *widget.Entry
	status      *widget.Label
	credential  *widget.Label
	address     *widget.Label
	context     *widget.Label
	notice      *widget.Label
	start       *widget.Button
	stop        *widget.Button
	authorize   *widget.Button
	copyAddress *widget.Button
}

func newDesktopPanel(application fyne.App, window fyne.Window, manager *managedAuth) *desktopPanel {
	manager.mu.RLock()
	p := &desktopPanel{app: application, window: window, manager: manager, agentKey: manager.state.AgentKey, managerKey: manager.state.ManagerKey}
	manager.mu.RUnlock()
	p.port = widget.NewEntry()
	p.port.SetText(strconv.Itoa(application.Preferences().IntWithFallback("port", 8080)))
	p.port.OnSubmitted = func(string) { p.startService() }
	p.status = widget.NewLabel("")
	p.status.TextStyle.Bold = true
	p.credential = widget.NewLabel("")
	p.address = widget.NewLabel("")
	p.context = widget.NewLabel("Last request context: -")
	p.notice = widget.NewLabel("")
	p.notice.Wrapping = fyne.TextWrapWord
	p.start = widget.NewButton("启动", p.startService)
	p.start.Importance = widget.HighImportance
	p.stop = widget.NewButton("停止", p.stopService)
	p.authorize = widget.NewButton("打开授权页", func() {
		if p.service != nil {
			p.open(p.service.address + "/auth")
		}
	})
	p.authorize.Importance = widget.HighImportance
	p.copyAddress = widget.NewButton("复制 Base URL", func() {
		if p.service != nil {
			p.copy(p.service.address+"/v1", "已复制 Base URL")
		}
	})
	p.refresh()
	return p
}

func (p *desktopPanel) startService() {
	if p.service != nil {
		return
	}
	port, err := strconv.Atoi(p.port.Text)
	if err != nil || port < 1 || port > 65535 {
		p.notice.SetText("请输入 1 至 65535 之间的端口。")
		return
	}
	service, err := startDesktopService(p.manager, port)
	if err != nil {
		p.notice.SetText("无法启动。请检查端口是否已被占用，或换一个端口。")
		return
	}
	p.service = service
	p.app.Preferences().SetInt("port", port)
	p.notice.SetText("")
	p.refresh()
}

func (p *desktopPanel) stopService() {
	if p.service != nil {
		_ = p.service.server.Close()
		p.service = nil
	}
	p.refresh()
}

func (p *desktopPanel) refresh() {
	if p.service != nil {
		select {
		case <-p.service.errors:
			p.service = nil
			p.notice.SetText("本机反代已停止。请重新启动。")
		default:
		}
	}
	if p.service == nil {
		p.status.SetText("未启动")
		p.address.SetText("启动后可获取地址")
		p.start.Enable()
		p.port.Enable()
		p.stop.Disable()
		p.authorize.Disable()
		p.copyAddress.Disable()
	} else {
		p.status.SetText("反代运行中")
		p.address.SetText(p.service.address + "/v1")
		p.start.Disable()
		p.port.Disable()
		p.stop.Enable()
		p.authorize.Enable()
		p.copyAddress.Enable()
	}
	context := "Last request context: -"
	if p.service != nil {
		if sizes := p.service.gateway.contextSize.Load(); sizes != nil {
			if sizes.sent == 0 {
				context = fmt.Sprintf("Last request context: %.1f KiB (blocked, budget %d KiB)", float64(sizes.original)/1024, sudaContentBudget/1024)
			} else {
				context = fmt.Sprintf("Last request context: %.1f -> %.1f KiB (budget %d KiB)", float64(sizes.original)/1024, float64(sizes.sent)/1024, sudaContentBudget/1024)
			}
		}
	}
	p.context.SetText(context)
	if p.manager.current() == "" {
		p.credential.SetText("苏大凭证未导入")
	} else {
		p.credential.SetText("苏大凭证已导入")
	}
}

func (p *desktopPanel) copy(value, message string) {
	p.app.Clipboard().SetContent(value)
	p.notice.SetText(message)
}

func (p *desktopPanel) open(address string) {
	u, err := url.Parse(address)
	if err == nil {
		err = p.app.OpenURL(u)
	}
	if err != nil {
		p.notice.SetText("无法打开浏览器。请手动访问本机授权页。")
	}
}

func (p *desktopPanel) content() fyne.CanvasObject {
	heading := widget.NewRichTextFromMarkdown("# " + desktopTitle)
	portRow := container.NewBorder(nil, nil, widget.NewLabel("端口"), container.NewHBox(p.start, p.stop), p.port)
	api := widget.NewCard("Agent 接入", "Chat Completions · Responses", container.NewVBox(
		container.NewBorder(nil, nil, widget.NewLabel("Base URL"), p.copyAddress, p.address),
		container.NewBorder(nil, nil, widget.NewLabel("模型"), widget.NewButton("复制模型", func() { p.copy(model, "已复制模型名") }), widget.NewLabel(model)),
		widget.NewButton("复制 Agent API Key", func() { p.copy(p.agentKey, "已复制 Agent API Key") }),
		p.context,
	))
	authorization := widget.NewCard("苏大授权", "", container.NewVBox(
		p.credential,
		container.NewGridWithColumns(2, p.authorize, widget.NewButton("复制管理密钥", func() {
			p.copy(p.managerKey, "已复制管理密钥")
		})),
	))
	guide := widget.NewHyperlink("扩展安装与接入说明", &url.URL{Scheme: "https", Host: "github.com", Path: "/www4399-super/suda-web-proxy"})
	main := container.NewVBox(heading, p.status, portRow, widget.NewSeparator(), api, authorization, guide, p.notice)
	return container.NewPadded(container.NewVScroll(main))
}

func desktopSmoke() error {
	dir, err := os.MkdirTemp("", "suda-desktop-smoke-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	manager, err := openManagedAuth(filepath.Join(dir, "auth.json"))
	if err != nil {
		return err
	}
	service, err := startDesktopService(manager, 0)
	if err != nil {
		return err
	}
	defer service.server.Close()
	client := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	request, err := http.NewRequest(http.MethodGet, service.address+"/v1/models/"+model, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+manager.state.AgentKey)
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var result struct{ ID string }
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&result) != nil || result.ID != model {
		return errors.New("desktop proxy smoke test did not receive the model")
	}
	return nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--self-test" {
		if err := desktopSmoke(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("Desktop proxy self-test passed")
		return
	}
	application := app.NewWithID("cn.edu.suda.sdai-proxy")
	application.Settings().SetTheme(desktopTheme{Theme: theme.DefaultTheme()})
	window := application.NewWindow(desktopTitle)
	window.Resize(fyne.NewSize(700, 585))
	dir, err := desktopDirectory()
	if err == nil {
		err = os.MkdirAll(dir, 0700)
	}
	if err != nil {
		dialog.ShowError(errors.New("无法创建本机数据目录。"), window)
		window.ShowAndRun()
		return
	}
	lock := flock.New(filepath.Join(dir, "desktop.lock"), flock.SetPermissions(0600))
	locked, err := lock.TryLock()
	if err != nil || !locked {
		dialog.ShowError(errors.New("本机已有一个苏大反代桌面应用，或数据目录不可用。"), window)
		window.ShowAndRun()
		return
	}
	defer lock.Unlock()
	manager, err := openManagedAuth(filepath.Join(dir, "auth.json"))
	if err != nil {
		dialog.ShowError(errors.New("无法打开本机凭证文件。"), window)
		window.ShowAndRun()
		return
	}
	panel := newDesktopPanel(application, window, manager)
	window.SetContent(panel.content())
	window.CenterOnScreen()
	panel.startService()
	if panel.service == nil && application.Preferences().IntWithFallback("port", 0) == 0 {
		panel.port.SetText("8081")
		panel.startService()
	}
	window.SetOnClosed(panel.stopService)
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				fyne.Do(panel.refresh)
			case <-done:
				return
			}
		}
	}()
	window.ShowAndRun()
}
