"""Run with Python Playwright and Chromium, or set LINZHUO_TEST_BROWSER=msedge."""

import os
import sys
import unittest
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import sync_playwright

ANDROID = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ANDROID.parent / "internal" / "viewer" / "tests"))
from test_key_release import ORIGIN, WEB, serve_viewer
from test_pointer_input import TEST_SETUP


def serve(route):
    path = urlsplit(route.request.url).path
    if path == "/":
        html = (WEB / "index.html").read_text("utf-8").replace(
            "</head>", '<link rel="stylesheet" href="/android.css">'
            '<script type="module" src="/android.js"></script></head>')
        route.fulfill(content_type="text/html", body=html)
    elif path in ["/android.js", "/android.css", "/nearby-resume.js"]:
        asset = ANDROID / "web" / path[1:]
        mime = "text/javascript" if asset.suffix == ".js" else "text/css"
        route.fulfill(content_type=mime, body=asset.read_bytes())
    else:
        serve_viewer(route, TEST_SETUP + """
            window.prepareMobileSession = () => {
                window.preparePointerTest();
                active.abort = new AbortController();
                active.video = {videoWidth: 640, videoHeight: 360};
                active.peer.close = () => {};
                attachClipboard(active.control, active);
                readyClipboard(active.control);
                window.dispatchControl = msg => active.control.dispatchEvent(new MessageEvent("message", {data: JSON.stringify(msg)}));
            };
        """)


class MobileViewerTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        playwright = sync_playwright().start()
        cls.addClassCleanup(playwright.stop)
        cls.browser = playwright.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
        cls.addClassCleanup(cls.browser.close)

    def setUp(self):
        self.page = self.browser.new_page(has_touch=True, viewport={"width": 360, "height": 760})
        self.addCleanup(self.page.close)
        self.page.add_init_script("""
            window.requests = [];
            window.uiCalls = [];
            window.linzhuoPhoneHost = {
                nearby: location.search === "?nearby",
                request: (...args) => requests.push(args),
                ui: {
                    keepScreenOn: active => uiCalls.push(["keepScreenOn", active]),
                    setOrientation: mode => uiCalls.push(["orientation", mode]),
                    writeClipboard: text => { uiCalls.push(["writeClipboard", text]); return true; },
                },
            };
            window.phoneState = detail => dispatchEvent(new CustomEvent("linzhuo-phone-host", {detail}));
        """)
        self.page.route("**/*", serve)
        self.page.goto(ORIGIN)
        self.page.wait_for_function("typeof linzhuoAndroidBack === 'function'")

    def test_pairing_and_host_permission(self):
        self.assertTrue(self.page.locator("#invite").is_visible())
        self.assertFalse(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertEqual(self.page.evaluate("requests"), [["status", False]])
        self.page.locator("#phone-allow-input").check()
        self.assertTrue(self.page.locator("#phone-start").is_disabled())
        self.page.locator("#phone-enable-accessibility").tap()
        self.page.evaluate("phoneState({accessibility:true})")
        self.page.locator("#phone-start").tap()
        self.page.evaluate("phoneState({sharing:true, inputEnabled:true, invite:'test', message:'共享中'})")
        self.assertTrue(self.page.locator("#phone-allow-input").is_disabled())
        self.page.locator("#phone-copy").tap()
        self.page.locator("#phone-stop").tap()
        self.assertEqual(self.page.evaluate("requests.slice(1)"), [
            ["accessibility", False], ["start", True], ["copy", False], ["stop", False]])
        self.page.evaluate("phoneState({sharing:false, accessibility:true})")
        self.assertFalse(self.page.locator("#phone-allow-input").is_checked())
        self.page.locator("#phone-start").tap()
        self.assertEqual(self.page.evaluate("requests.at(-1)"), ["start", False])

    def test_incoming_approval_is_bound_to_visible_request(self):
        for action, allowed, request_id in [("approve", False, "first"), ("reject", True, "second")]:
            self.page.evaluate("([allowed,id])=>phoneState({sharing:true,inputEnabled:false,controlRequested:allowed,pendingRequest:{id,name:'电脑',address:'192.168.2.3'}})",
                               [allowed, request_id])
            self.assertTrue(self.page.locator("#incoming").is_visible())
            self.assertEqual(self.page.locator("#allow-request").inner_text(), "允许操作" if allowed else "允许观看")
            self.page.locator("#allow-request" if action == "approve" else "#reject-request").tap()
            self.assertEqual(self.page.evaluate("requests.at(-1)"), [action, False, request_id])
            self.page.evaluate("phoneState({sharing:true})")
            self.assertFalse(self.page.locator("#incoming").is_visible())

    def test_nearby_list_and_denial_leave_manual_pairing_available(self):
        self.page.route("**/api/host/status", lambda r: r.fulfill(json={
            "available":True,"state":"idle","devices":[{"id":"a"*64,"name":"工作电脑","address":"192.168.2.8:48731"}]}))
        self.page.route("**/api/host/request", lambda r: r.fulfill(status=403, json={"error":"对方已拒绝"}))
        self.page.goto(ORIGIN + "/?nearby")
        self.page.locator("#device-list .device-card").tap()
        self.page.get_by_role("alert").filter(has_text="对方已拒绝").wait_for()
        self.assertTrue(self.page.locator("#invite").is_visible())

    def test_remembered_nearby_request_can_be_cancelled_on_reopen(self):
        self.page.add_init_script("localStorage.setItem('linzhuo.android.nearbyResume.v1', 'a'.repeat(64))")
        self.page.route("**/api/host/status", lambda r: r.fulfill(json={
            "available":True,"state":"idle","devices":[{"id":"a"*64,"name":"工作电脑","address":"192.168.2.8:48731"}]}))
        pending = []
        self.page.route("**/api/host/request", lambda r: pending.append(r))
        self.page.goto(ORIGIN + "/?nearby")
        self.page.get_by_text("正在重新连接 工作电脑…").wait_for()
        self.page.locator("#cancel-request").tap()
        self.assertFalse(self.page.locator("#outgoing").is_visible())
        self.assertIsNone(self.page.evaluate("localStorage.getItem('linzhuo.android.nearbyResume.v1')"))
        self.assertEqual(len(pending), 1)
        pending[0].fulfill(status=499, json={"error":"已取消"})

    def test_remote_touch_modes_orientation_and_back(self):
        self.page.evaluate("prepareMobileSession(); announce({input:true, positionedWheel:true})")
        self.page.locator('[data-touch-mode="right"]').tap()
        self.page.locator(".picture").tap()
        events = self.page.evaluate("delivered.filter(event => event.type === 'button')")
        self.assertEqual([(event["button"], event["down"]) for event in events], [(2, True), (2, False)])
        self.page.set_viewport_size({"width": 760, "height": 360})
        self.page.locator('[data-touch-mode="scroll"]').tap()
        self.page.evaluate("delivered.length = 0")
        bounds = self.page.locator(".picture").bounding_box()
        x, y = bounds["x"] + 70, bounds["y"] + 110
        cdp = self.page.context.new_cdp_session(self.page)
        for kind, points in [("touchStart", [{"x": x, "y": y}]),
                             ("touchMove", [{"x": x, "y": y - 43}]), ("touchEnd", [])]:
            cdp.send("Input.dispatchTouchEvent", {"type": kind, "touchPoints": points})
        events = self.page.evaluate("delivered")
        self.assertEqual([event["type"] for event in events], ["wheel"])
        self.assertAlmostEqual(events[0]["deltaY"], 43)
        self.assertTrue(self.page.locator("#android-disconnect").is_visible())
        self.page.evaluate("announce({input:false})")
        self.assertTrue(self.page.locator(".phone-view-only").is_visible())
        self.assertFalse(self.page.locator('[data-touch-mode="right"]').is_visible())
        self.assertTrue(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertTrue(self.page.locator("#invite").is_visible())
        self.assertFalse(self.page.evaluate("linzhuoAndroidBack()"))

    def test_ime_text_requires_supported_host_and_explicit_submit(self):
        self.page.evaluate("prepareMobileSession(); announce({hostOS:'linux', input:true})")
        self.assertFalse(self.page.locator("#android-type").is_visible())
        self.page.evaluate("announce({hostOS:'windows', input:true, clipboard:true})")
        self.page.locator("#android-type").tap()
        self.page.locator("#phone-text").fill("中文🌱")
        self.assertEqual(self.page.evaluate("delivered"), [])
        self.page.locator(".phone-text-dialog button[type=submit]").tap()
        events = self.page.evaluate("delivered")
        self.assertEqual([(e["type"], e["text"]) for e in events], [("clipboard-paste", "中文🌱")])
        self.page.locator("#android-type").tap()
        self.assertTrue(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertTrue(self.page.locator("#android-disconnect").is_visible())

    def test_trackpad_virtual_cursor_hover_click_and_middle(self):
        self.page.evaluate("prepareMobileSession(); announce({hostOS:'windows', input:true, positionedWheel:true})")
        self.assertTrue(self.page.locator("#virtual-cursor").is_hidden())
        self.page.locator("#mobile-pointer-style").tap()
        self.assertEqual(self.page.locator("#mobile-pointer-style").inner_text(), "触控板")
        self.assertTrue(self.page.locator("#virtual-cursor").is_visible())

        self.page.evaluate("delivered.length = 0")
        box = self.page.locator(".picture").bounding_box()
        cx, cy = box["x"] + box["width"] * 0.5, box["y"] + box["height"] * 0.5
        cdp = self.page.context.new_cdp_session(self.page)
        # Single-finger slide moves cursor (hover) without clicking
        cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": cx, "y": cy, "id": 1}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchMove", "touchPoints": [{"x": cx + 36, "y": cy + 18, "id": 1}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": []})
        self.page.wait_for_timeout(30)
        moves = self.page.evaluate("delivered")
        self.assertTrue(any(e["type"] == "move" for e in moves))
        self.assertFalse(any(e["type"] == "button" for e in moves))

        # Tap in trackpad mode clicks left button at virtual cursor
        self.page.evaluate("delivered.length = 0")
        cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": cx, "y": cy, "id": 2}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": []})
        buttons = self.page.evaluate("delivered.filter(e => e.type === 'button')")
        self.assertEqual([(e["button"], e["down"]) for e in buttons], [(0, True), (0, False)])

        # Middle button click works too
        self.page.locator('[data-touch-mode="middle"]').tap()
        self.page.evaluate("delivered.length = 0")
        cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": cx, "y": cy, "id": 3}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": []})
        buttons = self.page.evaluate("delivered.filter(e => e.type === 'button')")
        self.assertEqual([(e["button"], e["down"]) for e in buttons], [(1, True), (1, False)])

    def test_pinch_zoom_two_finger_scroll_and_right_tap(self):
        self.page.evaluate("prepareMobileSession(); announce({hostOS:'windows', input:true, positionedWheel:true})")
        box = self.page.locator(".picture").bounding_box()
        cx, cy = box["x"] + box["width"] * 0.5, box["y"] + box["height"] * 0.5
        cdp = self.page.context.new_cdp_session(self.page)

        # Two-finger quick tap sends right click even while in default left mode
        self.page.evaluate("delivered.length = 0")
        cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": cx - 20, "y": cy, "id": 1}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": cx - 20, "y": cy, "id": 1}, {"x": cx + 20, "y": cy, "id": 2}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": [{"x": cx + 20, "y": cy, "id": 2}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": []})
        buttons = self.page.evaluate("delivered.filter(e => e.type === 'button')")
        self.assertEqual([(e["button"], e["down"]) for e in buttons[-2:]], [(2, True), (2, False)])

        # Two-finger vertical drag at 1x sends remote wheel scroll
        self.page.evaluate("delivered.length = 0")
        cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": cx - 20, "y": cy, "id": 1}, {"x": cx + 20, "y": cy, "id": 2}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchMove", "touchPoints": [{"x": cx - 20, "y": cy - 35, "id": 1}, {"x": cx + 20, "y": cy - 35, "id": 2}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": []})
        self.assertTrue(any(e["type"] == "wheel" and e["deltaY"] > 0 for e in self.page.evaluate("delivered")))

        # Pinch spread zooms viewport and shows zoom reset chip
        cdp.send("Input.dispatchTouchEvent", {"type": "touchStart", "touchPoints": [{"x": cx - 25, "y": cy, "id": 1}, {"x": cx + 25, "y": cy, "id": 2}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchMove", "touchPoints": [{"x": cx - 60, "y": cy, "id": 1}, {"x": cx + 60, "y": cy, "id": 2}]})
        cdp.send("Input.dispatchTouchEvent", {"type": "touchEnd", "touchPoints": []})
        self.assertTrue(self.page.locator("#mobile-zoom-reset").is_visible())
        self.page.locator("#mobile-zoom-reset").tap()
        self.assertTrue(self.page.locator("#mobile-zoom-reset").is_hidden())

    def test_keyboard_drawer_linux_ascii_combos_sas_and_clipboard_pull(self):
        # Linux host (clipboard=false): keyboard drawer still allows direct ASCII typing & keys
        self.page.evaluate("prepareMobileSession(); announce({hostOS:'linux', input:true, clipboard:false})")
        self.page.locator("#mobile-keyboard").tap()
        self.assertTrue(self.page.locator("#mobile-kbd-drawer").is_visible())
        self.assertTrue(self.page.locator("#mobile-combo-sas").is_hidden())
        self.assertTrue(self.page.locator("#mobile-clip-pull").is_hidden())

        self.page.evaluate("delivered.length = 0")
        self.page.locator("#mobile-live-input").fill("Ab1!")
        self.page.locator("#mobile-live-send").tap()
        keys = [(e["code"], e["down"]) for e in self.page.evaluate("delivered") if e["type"] == "key"]
        self.assertIn(("ShiftLeft", True), keys)
        self.assertIn(("KeyA", True), keys)
        self.assertIn(("KeyB", True), keys)
        self.assertIn(("Digit1", True), keys)

        # Sticky Ctrl + Escape + macOS Cmd label + Windows SAS + reverse clipboard pull
        self.page.evaluate("delivered.length = 0")
        self.page.locator('[data-mod="ControlLeft"]').tap()
        self.page.locator('[data-key="KeyC"]').count()  # verify direct key buttons
        self.page.locator('[data-key="Escape"]').tap()
        keys = [(e["code"], e["down"]) for e in self.page.evaluate("delivered") if e["type"] == "key"]
        self.assertEqual(keys, [("ControlLeft", True), ("Escape", True), ("Escape", False), ("ControlLeft", False)])

        self.page.evaluate("announce({hostOS:'darwin', input:true, clipboard:true})")
        self.assertEqual(self.page.locator("#mobile-meta-key").inner_text(), "Cmd")
        self.page.evaluate("delivered.length = 0")
        self.page.locator('[data-combo="copy"]').tap()
        keys = [(e["code"], e["down"]) for e in self.page.evaluate("delivered") if e["type"] == "key"]
        self.assertEqual(keys, [("MetaLeft", True), ("KeyC", True), ("KeyC", False), ("MetaLeft", False)])

        # Windows unattended host: SAS button visible & reverse clipboard read copies to phone
        self.page.evaluate("announce({hostOS:'windows', serviceMode:true, input:true, clipboard:true})")
        self.assertTrue(self.page.locator("#mobile-combo-sas").is_visible())
        self.assertTrue(self.page.locator("#mobile-clip-pull").is_visible())
        self.page.evaluate("delivered.length = 0")
        self.page.locator("#mobile-combo-sas").tap()
        self.assertTrue(any(e["type"] == "sas" for e in self.page.evaluate("delivered")))

        self.page.evaluate("delivered.length = 0; uiCalls.length = 0")
        self.page.locator("#mobile-clip-pull").tap()
        req = self.page.evaluate("delivered.find(e => e.type === 'clipboard-read')")
        self.assertIsNotNone(req)
        self.page.evaluate("id => window.dispatchControl({type:'clipboard-result', id, text:'验证码 839201'})", req["id"])
        self.page.wait_for_function("uiCalls.some(c => c[0] === 'writeClipboard' && c[1] === '验证码 839201')")
        self.assertEqual(self.page.locator("#mobile-live-input").input_value(), "验证码 839201")

        # Back button closes drawer first before disconnecting
        self.assertTrue(self.page.evaluate("linzhuoAndroidBack()"))
        self.assertTrue(self.page.locator("#mobile-kbd-drawer").is_hidden())
        self.assertTrue(self.page.locator("#android-disconnect").is_visible())

    def test_rotate_collapse_and_keep_screen_on(self):
        self.page.evaluate("uiCalls.length = 0; prepareMobileSession(); announce({hostOS:'windows', input:true})")
        self.assertIn(["keepScreenOn", True], self.page.evaluate("uiCalls"))
        self.page.locator("#mobile-rotate").tap()
        self.assertIn(["orientation", "landscape"], self.page.evaluate("uiCalls"))
        self.assertEqual(self.page.locator("#mobile-rotate").inner_text(), "竖屏")

        self.page.locator("#mobile-collapse").tap()
        self.assertTrue(self.page.locator("#mobile-expand").is_visible())
        self.assertFalse(self.page.locator(".phone-tools").is_visible())
        self.page.locator("#mobile-expand").tap()
        self.assertTrue(self.page.locator(".phone-tools").is_visible())

        self.page.locator("#android-disconnect").tap()
        calls = self.page.evaluate("uiCalls")
        self.assertEqual(calls[-1][0] in ("keepScreenOn", "orientation"), True)
        self.assertIn(["keepScreenOn", False], calls)
        self.assertIn(["orientation", "auto"], calls)


if __name__ == "__main__":
    unittest.main()
