"""Browser regression coverage for large clipboard batches and file progress."""

import os
import unittest

from playwright.sync_api import expect, sync_playwright

from test_key_release import ORIGIN, serve_viewer


CLIPBOARD_TEST_SETUP = """
    const clipboardTestChannel = {
        readyState: "open",
        send(data) { window.clipboardCommands.push(JSON.parse(data)); },
    };
    const clipboardTestSession = { id: "remote-session", invite: "remote-invite" };
    window.clipboardCommands = [];
    window.lanremoteClipboard = (action) => action === "has-files" ? "1" : "71";
    window.clipboardSelect = (selected) => {
        attachClipboard(selected ? clipboardTestChannel : null, clipboardTestSession);
    };
    window.clipboardSelect(true);
    remote.hidden = false;
    readyClipboard(clipboardTestChannel);
    window.clipboardReceive = (message) => {
        clipboardMessage(clipboardTestChannel, message, JSON.stringify(message));
    };
    window.clipboardReceive({
        type: "capabilities", clipboard: true, clipboardFiles: true, clipboardFileBatches: true,
    });
    window.clipboardStart = (direction) => { void performClipboard(direction); };
    window.clipboardDisconnect = () => detachClipboard(clipboardTestChannel);
    const originalFetch = window.fetch;
    window.fetch = (url, options) => {
        if (!url.startsWith("/api/host/clipboard/")) return originalFetch(url, options);
        window.clipboardRequest = {
            url, headers: options.headers, body: JSON.parse(options.body),
        };
        const stream = new ReadableStream({
            start(controller) {
                options.signal.addEventListener("abort", () => {
                    window.clipboardAborted = true;
                    controller.error(options.signal.reason);
                }, { once: true });
                window.clipboardChunk = (text, done) => {
                    controller.enqueue(new TextEncoder().encode(text));
                    if (done) controller.close();
                };
            },
        });
        return Promise.resolve(new Response(stream, {
            headers: { "Content-Type": "application/x-ndjson; charset=utf-8" },
        }));
    };
"""


class ClipboardFileProgressTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        playwright = sync_playwright().start()
        cls.addClassCleanup(playwright.stop)
        cls.browser = playwright.chromium.launch(channel=os.getenv("LINZHUO_TEST_BROWSER"))
        cls.addClassCleanup(cls.browser.close)

    def setUp(self):
        self.page = self.browser.new_page()
        self.addCleanup(self.page.close)
        self.page.route("**/*", lambda route: serve_viewer(route, CLIPBOARD_TEST_SETUP))
        self.page.goto(ORIGIN + "/#desktop=test-key")
        self.page.wait_for_function("typeof window.clipboardStart === 'function'")
        self.transfer = self.page.locator("#clipboard-file-feedback")

    def test_upload_progress_and_batch_paste(self):
        self.page.evaluate("clipboardStart('paste')")
        expect(self.transfer).to_have_text("正在上传…")
        self.page.wait_for_function("typeof window.clipboardChunk === 'function'")
        request = self.page.evaluate("clipboardRequest")
        self.assertEqual(request["headers"]["Accept"], "application/x-ndjson")
        self.assertTrue(request["body"]["useBatch"])
        self.page.evaluate("""() => {
            clipboardChunk('{"completed":0,"total":128}\\n{"completed":64,', false);
            clipboardChunk('"total":128}\\n', false);
        }""")
        expect(self.transfer).to_have_text("正在上传 64/128 个文件")
        self.page.evaluate("clipboardSelect(false)")
        expect(self.transfer).to_be_hidden()
        self.page.evaluate("clipboardSelect(true)")
        expect(self.transfer).to_have_text("正在上传 64/128 个文件")
        self.page.evaluate("""() => {
            clipboardChunk('{"done":true,"batch":"uploaded-batch","count":128,"seq":71}\\n', true);
        }""")
        expect(self.transfer).to_have_text("正在写入对方剪贴板…")
        command = self.page.evaluate("clipboardCommands.at(-1)")
        self.assertEqual(command["type"], "clipboard-paste-files")
        self.assertEqual(command["fileBatch"], "uploaded-batch")
        self.assertEqual(command["fileCount"], 128)
        self.assertNotIn("files", command)
        self.page.evaluate("(id) => clipboardReceive({type:'clipboard-result',id})", command["id"])
        expect(self.transfer).to_have_text("已粘贴 128 个文件到对方电脑")
        expect(self.page.locator("#clipboard-feedback")).to_be_hidden()

    def test_download_does_not_report_success_for_missing_final_event(self):
        self.page.evaluate("clipboardStart('copy')")
        command = self.page.evaluate("clipboardCommands.at(-1)")
        self.assertEqual(command["type"], "clipboard-copy")
        self.assertTrue(command["fileBatches"])
        self.page.evaluate(
            """(id) => clipboardReceive({
                type: "clipboard-result", id, fileBatch: "remote-batch", fileCount: 37,
            })""",
            command["id"],
        )
        expect(self.transfer).to_have_text("正在下载 0/37 个文件")
        self.page.wait_for_function("typeof window.clipboardChunk === 'function'")
        request = self.page.evaluate("clipboardRequest")
        self.assertEqual(request["body"]["fileBatch"], "remote-batch")
        self.assertEqual(request["body"]["expectedSeq"], 71)
        self.page.evaluate("""() => {
            clipboardChunk('{"completed":11,"total":37}\\n', false);
        }""")
        expect(self.transfer).to_have_text("正在下载 11/37 个文件")
        self.page.evaluate("clipboardChunk('', true)")
        expect(self.transfer).to_have_text("文件传输未完成，请重试")
        expect(self.transfer).to_have_attribute("data-error", "true")

    def test_disconnect_aborts_upload_and_clears_status(self):
        self.page.evaluate("clipboardStart('paste')")
        self.page.wait_for_function("typeof window.clipboardChunk === 'function'")
        expect(self.transfer).to_be_visible()
        self.page.evaluate("clipboardDisconnect()")
        expect(self.transfer).to_be_hidden()
        self.assertTrue(self.page.evaluate("clipboardAborted"))
        self.assertEqual(self.page.evaluate("clipboardCommands"), [])
