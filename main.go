//go:build darwin

package main

import (
	_ "embed"
	"log"
	"strings"

	"github.com/egoist/mygo"
)

//go:embed resources/tray.png
var trayIcon []byte

func main() {
	ctrl, err := NewController()
	if err != nil {
		log.Fatalf("laninput: %v", err)
	}
	mygo.Bind(ctrl)

	mygo.App.WhenReady(func() {
		mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
			ctrl.shutdown()
		})

		// Menu bar utility: no Dock icon, the tray opens the window.
		mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
		ctrl.start()

		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "LanInput",
			Width:           1120,
			Height:          760,
			MinWidth:        900,
			MinHeight:       640,
			BackgroundColor: "light-dark(#f3eee4, #151619)",
			StateKey:        "main",
			URL:             "/",
		})
		win.OnClose(func(e *mygo.CloseEvent) {
			if e.Quitting {
				return
			}
			e.PreventDefault()
			win.Hide()
		})

		showWindow := func() {
			if win.IsMinimized() {
				win.Restore()
			}
			win.Show()
			win.Focus()
		}

		tray, err := mygo.NewTray(mygo.TrayOptions{
			ID:             "laninput",
			Icon:           trayIcon,
			IconIsTemplate: true,
			ToolTip:        "LanInput 局域网输入控制",
			Menu:           buildTrayMenu(ctrl, showWindow),
		})
		if err != nil {
			ctrl.log.Warnf("create tray icon: %v", err)
		} else {
			tray.OnMenuWillOpen(func() {
				tray.SetMenu(buildTrayMenu(ctrl, showWindow))
			})
		}

		if err := mygo.GlobalShortcut.Register("Ctrl+Alt+Space", func() {
			go func() {
				if err := ctrl.ToggleControl(); err != nil {
					ctrl.log.Infof("hotkey Ctrl+Alt+Space: %v", err)
				}
			}()
		}); err != nil {
			ctrl.log.Warnf("register global shortcut Ctrl+Alt+Space: %v", err)
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func connectionSummary(st AppState) string {
	c := st.Connection
	name := strings.TrimSpace(c.DeviceName)
	switch c.State {
	case "controlling":
		if name == "" {
			name = "远程设备"
		}
		return "正在控制 " + name
	case "connected":
		if name == "" {
			name = "远程设备"
		}
		return "已连接 " + name
	case "connecting":
		if name == "" {
			name = "远程设备"
		}
		return "正在连接 " + name + "…"
	case "reconnecting":
		if name == "" {
			name = "远程设备"
		}
		return "连接中断，正在重连 " + name + "…"
	case "error":
		return "连接失败"
	default:
		return "未连接"
	}
}

func buildTrayMenu(ctrl *Controller, showWindow func()) *mygo.Menu {
	st := ctrl.GetState()
	items := []*mygo.MenuItem{
		{Label: connectionSummary(st), Disabled: true},
	}
	if st.Pairing.Active {
		label := "等待配对确认"
		if st.Connection.State == "controlling" {
			label = "配对进行中"
		}
		if st.Pairing.State == "awaiting" && st.Pairing.Code != "" {
			label = "配对验证码 " + st.Pairing.Code
		}
		items = append(items, &mygo.MenuItem{Label: label, Disabled: true})
	}
	items = append(items,
		mygo.Separator(),
		&mygo.MenuItem{Label: "打开 LanInput", Click: func(*mygo.MenuItem, *mygo.Window) { showWindow() }},
	)

	switch st.Connection.State {
	case "connected":
		items = append(items, &mygo.MenuItem{
			Label: "开始远程控制",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				go func() {
					if err := ctrl.StartControl(); err != nil {
						ctrl.log.Warnf("start control from tray: %v", err)
					}
				}()
			},
		})
	case "controlling":
		items = append(items, &mygo.MenuItem{
			Label: "停止远程控制",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				go func() {
					if err := ctrl.StopControl(); err != nil {
						ctrl.log.Warnf("stop control from tray: %v", err)
					}
				}()
			},
		})
	case "connecting", "reconnecting":
		items = append(items, &mygo.MenuItem{Label: "开始远程控制", Disabled: true})
	default:
		items = append(items, &mygo.MenuItem{Label: "开始远程控制", Disabled: true})
	}
	if st.Connection.State != "disconnected" {
		items = append(items, &mygo.MenuItem{
			Label: "断开连接",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				go func() {
					if err := ctrl.Disconnect(); err != nil {
						ctrl.log.Warnf("disconnect from tray: %v", err)
					}
				}()
			},
		})
	}
	items = append(items, mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleQuit, Label: "退出 LanInput"})
	return mygo.NewMenu(items)
}
