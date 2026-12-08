"""Exercise receiver buffer telemetry at the WebRTC stats / data channel boundary."""

import os
import unittest

from playwright.sync_api import sync_playwright

if __package__:
    from .test_key_release import ORIGIN, serve_viewer
else:
    from test_key_release import ORIGIN, serve_viewer


SETUP = """
const statsSession = {key: "stats-test", hasFrame: true, picture: document.createElement("div"),
  video: document.createElement("video"), peer: {}, control: {readyState: "open",
    send: data => { window.telemetryResult = JSON.parse(data); }
  }};
sessions.set(statsSession.key, statsSession);
window.reportTelemetry = async rows => {
  statsSession.lastTelemetrySent = 0;
  statsSession.peer.getStats = async () => new Map(rows.map(row => [row.id, row]));
  await updateStats(statsSession);
  return window.telemetryResult;
};
"""


class TelemetryTest(unittest.TestCase):
    def test_buffer_windows(self):
        with sync_playwright() as playwright:
            browser = playwright.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
            page = browser.new_page()
            page.route("**/*", lambda route: serve_viewer(route, SETUP))
            page.goto(ORIGIN)
            page.wait_for_function("typeof window.reportTelemetry === 'function'")

            video = dict(type="inbound-rtp", kind="video", id="v", ssrc=1, timestamp=1000,
                         jitterBufferEmittedCount=100, jitterBufferDelay=12,
                         jitterBufferMinimumDelay=2, jitterBufferTargetDelay=8)
            audio = dict(type="inbound-rtp", kind="audio", id="a", ssrc=2, timestamp=1000,
                         jitterBufferEmittedCount=48000, jitterBufferDelay=3000)

            def sample():
                result = page.evaluate("rows => window.reportTelemetry(rows)", [video, audio])
                return [result[key] for key in ("jbMs", "jbMinMs", "jbTargetMs", "audioJbMs")]

            self.assertEqual(sample(), [-1, -1, -1, -1])
            video.update(timestamp=2000, jitterBufferEmittedCount=160, jitterBufferDelay=21,
                         jitterBufferMinimumDelay=2, jitterBufferTargetDelay=14)
            audio.update(timestamp=2000, jitterBufferEmittedCount=96000, jitterBufferDelay=4920)
            self.assertEqual(sample(), [150, 0, 100, 40])
            video.update(timestamp=3000, jitterBufferEmittedCount=180, jitterBufferDelay=1)
            del video["jitterBufferTargetDelay"]
            audio.update(ssrc=3, timestamp=3000, jitterBufferEmittedCount=144000, jitterBufferDelay=7200)
            self.assertEqual(sample(), [-1, 0, -1, -1])
            video.update(id="replacement", timestamp=4000, jitterBufferEmittedCount=200, jitterBufferDelay=3)
            audio.update(timestamp=4000)
            self.assertEqual(sample(), [-1, -1, -1, -1])
            browser.close()


if __name__ == "__main__":
    unittest.main()
