"""Windowed HUD 3s auto-hide, hover reveal, pin/collapse toggle, and OS-native shortcuts."""

import mimetypes
import os
import unittest
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright


WEB = Path(__file__).resolve().parents[1] / "web"
ORIGIN = "http://linzhuo.test"

TEST_HOOK = """
window.enterMockRemote = (opts = {}) => {
  window.sentMessages = [];
  window.fullscreenCalls = [];
  window.lanremoteFullscreen = async (flag) => {
    window.fullscreenCalls.push(flag);
    return true;
  };
  const channel = {
    readyState: "open",
    send(data) { window.sentMessages.push(JSON.parse(data)); },
    close() {},
  };
  const picture = document.createElement("div");
  picture.className = "picture";
  const video = document.createElement("video");
  picture.append(video);
  screenStage.replaceChildren(picture);
  const session = {
    key: "mock-win",
    name: "Studio-PC",
    invite: "lanremote://192.168.10.39:48731?t=abc#fp",
    hostOS: opts.hostOS || "windows",
    serviceMode: Boolean(opts.serviceMode),
    inputSupported: true,
    clipboardSupported: true,
    clipboardFilesSupported: true,
    micSupported: true,
    liveQualitySupported: true,
    hasFrame: true,
    preset: "auto",
    statusLabel: "已连接",
    statusLive: true,
    statsText: "1080p · 60fps",
    control: channel,
    peer: { connectionState: "connected" },
    picture,
    video,
  };
  sessions.clear();
  sessions.set(session.key, session);
  active = null;
  activateSession(session);
  captureInput();
};
"""


def serve_viewer(route, append_app_js=""):
    path = urlsplit(route.request.url).path
    if path == "/api/logs/client":
        route.fulfill(status=204, body="")
        return
    if path.startswith("/api/host/"):
        route.fulfill(json={"available": True, "name": "Local", "state": "waiting", "devices": []})
        return
    asset = WEB / (path.strip("/") or "index.html")
    if asset.parent != WEB or not asset.is_file():
        route.fulfill(status=404, body="")
        return
    if asset.name == "app.js" and append_app_js:
        route.fulfill(content_type="text/javascript", body=asset.read_text("utf-8") + append_app_js)
    else:
        mime = "text/javascript" if asset.suffix == ".js" else mimetypes.guess_type(asset.name)[0]
        route.fulfill(content_type=mime, body=asset.read_bytes())


class HudAndPlatformShortcutsTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        playwright = sync_playwright().start()
        cls.addClassCleanup(playwright.stop)
        cls.browser = playwright.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
        cls.addClassCleanup(cls.browser.close)

    def open_page(self, platform_name):
        page = self.browser.new_page(viewport={"width": 1100, "height": 720})
        self.addCleanup(page.close)
        page.add_init_script(f"window.__linzhuoPlatform = {platform_name!r};")
        page.route("**/*", lambda route: serve_viewer(route, TEST_HOOK))
        page.goto(ORIGIN + "/#desktop=test-key")
        page.wait_for_function("typeof window.enterMockRemote === 'function'")
        return page

    def test_windowed_hud_autohides_after_3s_reveals_on_hover_and_pins(self):
        page = self.open_page("windows")
        page.evaluate("window.enterMockRemote()")

        hud = page.locator("#remote-hud")
        hotzone = page.locator("#hud-hotzone")
        pin_btn = page.locator("#hud-pin-btn")
        collapse_btn = page.locator("#hud-collapse-btn")

        # 1. On entering remote session in windowed mode, HUD peeks immediately in autohide mode.
        expect(hud).to_have_attribute("data-autohide", "true")
        expect(hud).to_have_attribute("data-peek", "true")
        expect(hotzone).to_have_attribute("data-collapsed", "false")

        screen_box = page.locator("#screen").bounding_box()
        top_x = screen_box["x"] + screen_box["width"] / 2
        top_y = screen_box["y"] + 2

        # 2. Moving cursor on canvas stays visible during the initial 3s window, then auto-hides.
        page.mouse.move(top_x, screen_box["y"] + 240)
        page.wait_for_timeout(1200)
        expect(hud).to_have_attribute("data-peek", "true")
        page.wait_for_timeout(2200)
        self.assertIsNone(hud.get_attribute("data-peek"))
        expect(hotzone).to_have_attribute("data-collapsed", "true")

        # 3. Moving mouse to top edge of remote screen reveals HUD again.
        page.mouse.move(top_x, top_y)
        expect(hud).to_have_attribute("data-peek", "true")
        expect(hotzone).to_have_attribute("data-collapsed", "false")

        # 4. Clicking collapse folds immediately without waiting 3s.
        collapse_btn.click()
        self.assertIsNone(hud.get_attribute("data-peek"))
        expect(hotzone).to_have_attribute("data-collapsed", "true")

        # 5. Reveal via top edge and pin HUD permanently in windowed mode.
        page.mouse.move(top_x, top_y)
        expect(hud).to_have_attribute("data-peek", "true")
        pin_btn.click()
        expect(pin_btn).to_have_attribute("aria-pressed", "true")
        self.assertIsNone(hud.get_attribute("data-autohide"))
        self.assertEqual(page.evaluate("localStorage.getItem('linzhuo.hudPinned.v1')"), "1")

        # 6. Unpinning immediately collapses back to auto-hide mode.
        pin_btn.click()
        expect(pin_btn).to_have_attribute("aria-pressed", "false")
        expect(hud).to_have_attribute("data-autohide", "true")
        self.assertIsNone(hud.get_attribute("data-peek"))

    def test_macos_native_shortcuts_display_and_trigger(self):
        page = self.open_page("darwin")
        page.evaluate("window.enterMockRemote({ hostOS: 'windows', serviceMode: true })")

        # HUD reflects macOS native shortcuts (no F11 / F8 / Alt / End).
        expect(page.locator("#shortcut-fullscreen-keys")).to_have_text("Ctrl+Cmd+F")
        expect(page.locator("#input-hint kbd")).to_have_text("Ctrl+Cmd+Esc")
        expect(page.locator("#shortcut-mic-keys")).to_have_text("Ctrl+Option+M")
        self.assertIn("Ctrl+Option+Delete", page.locator("#hud-send-sas").get_attribute("title"))

        # Ctrl+Cmd+F toggles native fullscreen on macOS.
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'KeyF', key: 'f', ctrlKey: true, metaKey: true, bubbles: true, cancelable: true
            }));
        }""")
        page.wait_for_function("window.fullscreenCalls.length === 1 && window.fullscreenCalls[0] === true")

        # Ctrl+Cmd+Esc exits fullscreen / releases input on macOS.
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'Escape', key: 'Escape', ctrlKey: true, metaKey: true, bubbles: true, cancelable: true
            }));
        }""")
        page.wait_for_function("window.fullscreenCalls.length === 2 && window.fullscreenCalls[1] === false")

        # Re-capture and test Ctrl+Cmd+Esc releases input in windowed mode.
        page.evaluate("window.enterMockRemote({ hostOS: 'windows', serviceMode: true })")
        expect(page.locator("#screen")).to_have_attribute("data-captured", "true")
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'Escape', key: 'Escape', ctrlKey: true, metaKey: true, bubbles: true, cancelable: true
            }));
        }""")
        expect(page.locator("#screen")).to_have_attribute("data-captured", "false")

        # Ctrl+Option+Backspace sends Ctrl+Alt+Del (SAS) to Windows service host.
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'Backspace', key: 'Backspace', ctrlKey: true, altKey: true, bubbles: true, cancelable: true
            }));
        }""")
        self.assertTrue(any(m.get("type") == "sas" for m in page.evaluate("window.sentMessages")))

        # Settings modal shows all 6 customizable macOS shortcuts with native defaults.
        page.evaluate("document.querySelector('#open-settings').click()")
        page.locator('.settings-nav-item[data-settings-tab="input"]').click()
        expect(page.locator("#platform-shortcuts-os")).to_have_text("macOS")
        expect(page.locator("#shortcut-fullscreen-btn")).to_have_text("Ctrl+Cmd+F")
        expect(page.locator("#shortcut-release-btn")).to_have_text("Ctrl+Cmd+Esc")
        expect(page.locator("#shortcut-mic-btn")).to_have_text("Ctrl+Option+M")
        expect(page.locator("#shortcut-sas-btn")).to_have_text("Ctrl+Option+Delete")
        expect(page.locator("#shortcut-prev-btn")).to_have_text("Ctrl+Cmd+←")
        expect(page.locator("#shortcut-next-btn")).to_have_text("Ctrl+Cmd+→")

        # Customizing fullscreen to F12 updates button + HUD live and triggers fullscreen on F12.
        page.locator("#shortcut-fullscreen-btn").click()
        expect(page.locator("#shortcut-fullscreen-btn")).to_have_text("请按下快捷键…")
        page.keyboard.press("F12")
        expect(page.locator("#shortcut-fullscreen-btn")).to_have_text("F12")
        expect(page.locator("#shortcut-fullscreen-keys")).to_have_text("F12")

        # Duplicate shortcut conflict is rejected with clear action name.
        page.locator("#shortcut-release-btn").click()
        page.keyboard.press("F12")
        expect(page.locator("#shortcut-error")).to_contain_text("全屏 / 退出全屏")

        # Customizing release to Ctrl+Option+Esc works (modified Esc does not cancel recording!).
        page.evaluate("""() => {
            document.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'Escape', key: 'Escape', ctrlKey: true, altKey: true, bubbles: true, cancelable: true
            }));
        }""")
        expect(page.locator("#shortcut-release-btn")).to_have_text("Ctrl+Option+Esc")

        # Close settings and verify custom F12 toggles fullscreen (while old Ctrl+Cmd+F no longer steals it).
        page.locator("#close-settings").click()
        page.evaluate("window.fullscreenCalls = []")
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'KeyF', key: 'f', ctrlKey: true, metaKey: true, bubbles: true, cancelable: true
            }));
        }""")
        self.assertEqual(page.evaluate("window.fullscreenCalls"), [])
        page.keyboard.press("F12")
        page.wait_for_function("window.fullscreenCalls.length === 1 && window.fullscreenCalls[0] === true")

        # Reset restores all 6 macOS defaults cleanly.
        page.evaluate("document.querySelector('#open-settings').click()")
        page.locator('.settings-nav-item[data-settings-tab="input"]').click()
        page.locator("#shortcut-reset").click()
        expect(page.locator("#shortcut-fullscreen-btn")).to_have_text("Ctrl+Cmd+F")
        expect(page.locator("#shortcut-release-btn")).to_have_text("Ctrl+Cmd+Esc")
        expect(page.locator("#shortcut-fullscreen-keys")).to_have_text("Ctrl+Cmd+F")

    def test_linux_native_shortcuts_avoid_workspace_conflicts(self):
        page = self.open_page("linux")
        page.evaluate("window.enterMockRemote({ hostOS: 'windows' })")

        expect(page.locator("#shortcut-fullscreen-keys")).to_have_text("F11")
        expect(page.locator("#input-hint kbd")).to_have_text("F8")
        expect(page.locator("#shortcut-mic-keys")).to_have_text("Ctrl+Alt+M")

        # Linux fallback Ctrl+Alt+F enters fullscreen, Ctrl+Alt+G exits/releases.
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'KeyF', key: 'f', ctrlKey: true, altKey: true, bubbles: true, cancelable: true
            }));
        }""")
        page.wait_for_function("window.fullscreenCalls.length === 1 && window.fullscreenCalls[0] === true")
        page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent('keydown', {
                code: 'KeyG', key: 'g', ctrlKey: true, altKey: true, bubbles: true, cancelable: true
            }));
        }""")
        page.wait_for_function("window.fullscreenCalls.length === 2 && window.fullscreenCalls[1] === false")

        # Linux default switch shortcut uses Ctrl+Alt+[/] instead of GNOME's Ctrl+Alt+←/→.
        page.evaluate("document.querySelector('#open-settings').click()")
        page.locator('.settings-nav-item[data-settings-tab="input"]').click()
        expect(page.locator("#platform-shortcuts-os")).to_have_text("Linux")
        expect(page.locator("#shortcut-prev-btn")).to_have_text("Ctrl+Alt+[")
        expect(page.locator("#shortcut-next-btn")).to_have_text("Ctrl+Alt+]")

    def test_macos_green_button_fullscreen_unifies_with_remote_fullscreen(self):
        page = self.open_page("darwin")

        # On the Home page (no remote session), green-button hook returns False so macOS handles it.
        self.assertFalse(page.evaluate("window.__linzhuoMacWindowFullscreenToggle()"))

        # Enter remote session: green-button hook returns True and enters our borderless fullscreen.
        page.evaluate("window.enterMockRemote({ hostOS: 'windows' })")
        self.assertTrue(page.evaluate("window.__linzhuoMacWindowFullscreenToggle()"))
        page.wait_for_function("window.fullscreenCalls.length === 1 && window.fullscreenCalls[0] === true")
        expect(page.locator("body")).to_have_attribute("data-fullscreen", "native")
        expect(page.locator("#shortcut-fullscreen-label")).to_have_text("退出全屏")

        # Calling green-button hook again cleanly leaves our fullscreen.
        self.assertTrue(page.evaluate("window.__linzhuoMacWindowFullscreenToggle()"))
        page.wait_for_function("window.fullscreenCalls.length === 2 && window.fullscreenCalls[1] === false")
        self.assertIsNone(page.locator("body").get_attribute("data-fullscreen"))
        expect(page.locator("#shortcut-fullscreen-label")).to_have_text("全屏")

        # If macOS enters native Fullscreen Space before connecting, connecting syncs into remote fullscreen.
        page2 = self.open_page("darwin")
        page2.evaluate("window.__linzhuoNativeFullscreenChanged(true)")
        expect(page2.locator("body")).to_have_attribute("data-macos-space", "true")
        self.assertIsNone(page2.locator("body").get_attribute("data-fullscreen"))
        page2.evaluate("window.enterMockRemote({ hostOS: 'windows' })")
        expect(page2.locator("body")).to_have_attribute("data-fullscreen", "native")
        expect(page2.locator("#shortcut-fullscreen-label")).to_have_text("退出全屏")
        page2.evaluate("window.__linzhuoNativeFullscreenChanged(false)")
        self.assertIsNone(page2.locator("body").get_attribute("data-fullscreen"))
        self.assertIsNone(page2.locator("body").get_attribute("data-macos-space"))
