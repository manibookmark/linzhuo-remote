"""Pointer Events regression using Chromium's actual touch input and pointer capture."""

import os
import unittest

from playwright.sync_api import sync_playwright

if __package__:
    from .test_key_release import ORIGIN, serve_viewer
else:
    from test_key_release import ORIGIN, serve_viewer


TEST_SETUP = """
window.preparePointerTest = () => {
    workspace.hidden = true;
    remote.hidden = false;
    document.body.dataset.remote = "true";
    loading.hidden = true;
    const picture = document.createElement("div");
    picture.className = "picture";
    picture.style.width = "200px";
    picture.style.height = "160px";
    screenStage.appendChild(picture);
    window.delivered = [];
    const channel = name => Object.assign(new EventTarget(), {
        readyState: "open", bufferedAmount: 0,
        send(data) { window.delivered.push({channel: name, ...JSON.parse(data)}); }
    });
    active = {key: "test", picture, hasFrame: true, peer: Object.assign(new EventTarget(), {connectionState: "connected"}),
        control: channel("control"), pointer: channel("pointer"), sequence: 0, lastControlSequence: 0};
    sessions.set(active.key, active);
    monitorSession(active);
    window.announce = properties => active.control.dispatchEvent(new MessageEvent("message", {
        data: JSON.stringify({type: "capabilities", ...properties})
    }));
    window.localFullscreenReady = canView;
};
"""


class PointerInputTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        playwright = sync_playwright().start()
        cls.addClassCleanup(playwright.stop)
        cls.browser = playwright.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
        cls.addClassCleanup(cls.browser.close)

    def setUp(self):
        self.page = self.browser.new_page(has_touch=True, viewport={"width": 800, "height": 600})
        self.addCleanup(self.page.close)
        self.page.route("**/*", lambda route: serve_viewer(route, TEST_SETUP))
        self.page.goto(ORIGIN)
        self.page.evaluate("window.preparePointerTest()")
        self.cdp = self.page.context.new_cdp_session(self.page)
        self.box = self.page.locator(".picture").bounding_box()

    def point(self, x, y, finger=1):
        return {"x": self.box["x"] + x * self.box["width"],
                "y": self.box["y"] + y * self.box["height"], "id": finger}

    def touch(self, kind, *points):
        self.cdp.send("Input.dispatchTouchEvent", {"type": kind, "touchPoints": list(points)})

    def events(self):
        return self.page.evaluate("window.delivered")

    def test_tap_and_drag(self):
        start = self.point(.25, .75)
        self.page.touchscreen.tap(start["x"], start["y"])
        tap = self.events()
        self.assertEqual([(e["type"], e["button"], e["down"]) for e in tap],
                         [("button", 0, True), ("button", 0, False)])
        for e in tap:
            self.assertAlmostEqual(e["x"], .25, places=2)
            self.assertAlmostEqual(e["y"], .75, places=2)
        self.touch("touchStart", start)
        self.touch("touchMove", self.point(.65, .2))
        self.touch("touchMove", self.point(1.1, .5))
        self.touch("touchEnd")
        drag = self.events()[len(tap):]
        self.assertEqual((drag[0]["type"], drag[0]["down"]), ("button", True))
        self.assertTrue(any(e["type"] == "move" for e in drag))
        self.assertTrue(all(e["channel"] == "control" for e in drag))
        self.assertEqual((drag[-1]["type"], drag[-1]["down"], drag[-1]["x"]), ("button", False, 1))
        self.assertEqual([e["seq"] for e in drag], sorted(e["seq"] for e in drag))

    def test_second_finger_cancel_and_next_tap(self):
        first, second = self.point(.3, .5), self.point(.8, .8, finger=2)
        self.touch("touchStart", first)
        self.touch("touchStart", first, second)
        self.touch("touchMove", first, self.point(.6, .6, finger=2))
        self.touch("touchCancel")
        events = self.events()
        self.assertEqual([e["down"] for e in events if e["type"] == "button"], [True])
        self.assertEqual(events[-1]["type"], "release")
        self.assertFalse(any(e["type"] == "move" and e["x"] > .5 for e in events))
        self.page.touchscreen.tap(first["x"], first["y"])
        self.assertEqual([e["down"] for e in self.events()[len(events):] if e["type"] == "button"], [True, False])

    def test_mouse_and_local_controls(self):
        self.page.locator("#hud-quality-btn").tap()
        self.assertFalse(self.page.locator("#hud-quality-popover").is_hidden())
        self.page.locator("#hud-quality-btn").tap()
        margin = self.point(-.25, .5)
        self.page.touchscreen.tap(margin["x"], margin["y"])
        self.assertEqual(self.events(), [])
        pos = self.point(.5, .5)
        self.page.mouse.click(pos["x"], pos["y"], button="right")
        buttons = [e for e in self.events() if e["type"] == "button"]
        self.assertEqual([(e["button"], e["down"]) for e in buttons], [(2, True), (2, False)])

    def test_losing_capture_releases_touch(self):
        self.page.evaluate("""() => document.querySelector("#screen").addEventListener(
            "gotpointercapture", event => { window.capturedFinger = event.pointerId; }, {once:true})""")
        self.touch("touchStart", self.point(.3, .5))
        self.touch("touchMove", self.point(.4, .5))
        self.page.evaluate("document.querySelector('#screen').releasePointerCapture(window.capturedFinger)")
        self.touch("touchMove", self.point(.5, .5))
        self.touch("touchEnd")
        events = self.events()
        self.assertEqual(events[-1]["type"], "release")
        self.assertEqual([e["down"] for e in events if e["type"] == "button"], [True])

    def test_view_only_and_legacy_capabilities(self):
        pos = self.point(.5, .5)
        self.page.evaluate("announce({hostOS:'harmonyos', input:false})")
        self.assertEqual(self.page.locator("#input-hint").inner_text(), "仅观看")
        self.assertTrue(self.page.evaluate("localFullscreenReady()"))
        self.assertTrue(self.page.locator("#hud-send-sas").is_hidden())
        self.assertTrue(self.page.locator("#shortcut-clip").is_hidden())
        self.assertTrue(self.page.locator("#shortcut-mic").is_hidden())
        self.page.touchscreen.tap(pos["x"], pos["y"])
        self.page.mouse.click(pos["x"], pos["y"])
        self.page.mouse.wheel(0, 80)
        self.page.keyboard.press("j")
        self.page.keyboard.press("Control+v")
        self.assertEqual(self.events(), [])
        self.assertEqual(self.page.locator("#screen").get_attribute("data-captured"), "false")
        self.page.reload()
        self.page.evaluate("window.preparePointerTest(); announce({hostOS:'linux'})")
        self.page.touchscreen.tap(pos["x"], pos["y"])
        self.assertEqual([e["down"] for e in self.events() if e["type"] == "button"], [True, False])

    def test_view_only_announced_during_drag_releases_input(self):
        pos = self.point(.5, .5)
        self.touch("touchStart", pos)
        self.page.evaluate("announce({input:false, hostOS:'harmonyos'})")
        self.touch("touchMove", self.point(.6, .5))
        self.touch("touchEnd")
        self.page.keyboard.press("j")
        self.assertEqual([e["type"] for e in self.events()], ["button", "release"])
        self.assertEqual(self.page.locator("#screen").get_attribute("data-captured"), "false")


if __name__ == "__main__":
    unittest.main()
