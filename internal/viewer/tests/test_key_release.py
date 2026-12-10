"""Run with Python Playwright and Chromium. Set LINZHUO_TEST_BROWSER=msedge to use Edge."""

import mimetypes
import os
import unittest
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import sync_playwright


WEB = Path(__file__).resolve().parents[1] / "web"
ORIGIN = "http://linzhuo.test"


def serve_viewer(route, setup):
    path = urlsplit(route.request.url).path
    asset = WEB / (path.strip("/") or "index.html")
    if asset.parent != WEB or not asset.is_file():
        route.fulfill(status=404, body="")
        return
    if asset.name == "app.js":
        route.fulfill(content_type="text/javascript", body=asset.read_text("utf-8") + setup)
    else:
        mime = "text/javascript" if asset.suffix == ".js" else mimetypes.guess_type(asset.name)[0]
        route.fulfill(content_type=mime, body=asset.read_bytes())


class KeyReleaseTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        playwright = sync_playwright().start()
        cls.addClassCleanup(playwright.stop)
        cls.browser = playwright.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
        cls.addClassCleanup(cls.browser.close)

    def setUp(self):
        self.page = self.browser.new_page()
        self.addCleanup(self.page.close)
        self.page.route("**/*", lambda route: serve_viewer(route, """
            window.captureTestChannel = (channel) => {
                active = { control: channel, hostOS: "linux" };
                captured = true;
                updateInputHint();
            };
        """))
        self.page.goto(ORIGIN)
        self.page.wait_for_function("typeof window.captureTestChannel === 'function'")

    def capture(self, failures):
        self.page.evaluate("""failures => {
            window.delivered = [];
            window.testChannelClosed = false;
            window.captureTestChannel({
                readyState: "open",
                send(data) {
                    const message = JSON.parse(data);
                    const kind = message.type === "key" ? (message.down ? "down" : "up") : message.type;
                    if (failures.includes(kind)) throw new DOMException("send failed", "OperationError");
                    window.delivered.push(kind);
                },
                close() { window.testChannelClosed = true; }
            });
        }""", failures)

    def state(self):
        return self.page.evaluate("""() => [
            window.delivered, window.testChannelClosed, document.querySelector("#screen").dataset.captured
        ]""")

    def test_normal_press_stays_captured(self):
        self.capture([])
        self.page.keyboard.press("j")
        self.assertEqual(self.state(), [["down", "up"], False, "true"])

    def test_failed_keyup_releases_host_input_and_stops_capture(self):
        self.capture(["up"])
        self.page.keyboard.press("j")
        self.assertEqual(self.state(), [["down", "release"], False, "false"])
        self.page.keyboard.press("k")
        self.assertEqual(self.page.evaluate("window.delivered"), ["down", "release"])

    def test_failed_release_closes_the_control_channel(self):
        self.capture(["up", "release"])
        self.page.keyboard.press("j")
        self.assertEqual(self.state(), [["down"], True, "false"])

    def test_release_shortcut_with_held_key_closes_unusable_channel(self):
        self.capture(["release"])
        self.page.keyboard.down("j")
        self.page.keyboard.press("F8")
        self.assertEqual(self.state(), [["down"], True, "false"])

    def test_release_shortcut_with_no_held_key_keeps_session(self):
        self.capture(["release"])
        self.page.keyboard.press("F8")
        self.assertEqual(self.state(), [[], False, "false"])

    def test_question_mark_and_ime_shift_reconciliation(self):
        self.page.evaluate("""() => {
            window.sentKeys = [];
            window.captureTestChannel({
                readyState: "open",
                send(data) {
                    const m = JSON.parse(data);
                    if (m.type === "key") window.sentKeys.push([m.code, m.down]);
                },
                close() {}
            });
        }""")
        # 1. Missed Shift keydown (IME swallowed Shift): Slash arrives with shiftKey=true.
        self.page.evaluate("""() => {
            window.dispatchEvent(new KeyboardEvent("keydown", { key: "?", code: "Slash", shiftKey: true, cancelable: true }));
            window.dispatchEvent(new KeyboardEvent("keyup", { key: "?", code: "Slash", shiftKey: false, cancelable: true }));
        }""")
        self.assertEqual(
            self.page.evaluate("window.sentKeys"),
            [["ShiftLeft", True], ["Slash", True], ["Slash", False], ["ShiftLeft", False]],
        )

        # 2. WKWebView Chinese IME empty event.code with full-width question mark '？'.
        self.page.evaluate("""() => {
            window.sentKeys = [];
            window.dispatchEvent(new KeyboardEvent("keydown", { key: "？", code: "", shiftKey: false, cancelable: true }));
            window.dispatchEvent(new KeyboardEvent("keyup", { key: "Unidentified", code: "", shiftKey: false, cancelable: true }));
        }""")
        self.assertEqual(
            self.page.evaluate("window.sentKeys"),
            [["ShiftLeft", True], ["Slash", True], ["Slash", False], ["ShiftLeft", False]],
        )

        # 3. Stale stuck ShiftLeft is released automatically before the next unshifted key.
        self.page.evaluate("""() => {
            window.sentKeys = [];
            window.dispatchEvent(new KeyboardEvent("keydown", { key: "Shift", code: "ShiftLeft", shiftKey: true, cancelable: true }));
            window.dispatchEvent(new KeyboardEvent("keydown", { key: ",", code: "Comma", shiftKey: false, cancelable: true }));
            window.dispatchEvent(new KeyboardEvent("keyup", { key: ",", code: "Comma", shiftKey: false, cancelable: true }));
        }""")
        self.assertEqual(
            self.page.evaluate("window.sentKeys"),
            [["ShiftLeft", True], ["ShiftLeft", False], ["Comma", True], ["Comma", False]],
        )


if __name__ == "__main__":
    unittest.main()
