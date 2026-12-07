"""Exercise the inspection APK against viewerhost on an Android emulator."""
import argparse
import json
import pathlib
import subprocess
import tempfile
import time
import urllib.request

import websocket


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--adb", required=True)
    parser.add_argument("--adb-port", default="5037")
    parser.add_argument("--device", required=True)
    parser.add_argument("--host", required=True)
    args = parser.parse_args()
    if not args.device.startswith("emulator-"):
        parser.error("--device must identify an emulator")
    adb = [args.adb, "-P", args.adb_port, "-s", args.device]
    pid = subprocess.check_output(adb + ["shell", "pidof", "net.linzhuo.android"], text=True).strip()
    port = subprocess.check_output(adb + ["forward", "tcp:0", "localabstract:webview_devtools_remote_" + pid], text=True).strip()
    try:
        pages = json.load(urllib.request.urlopen(f"http://127.0.0.1:{port}/json"))
        page = next(p for p in pages if p["url"] == "https://appassets.androidplatform.net/index.html")
        ws = websocket.create_connection(page["webSocketDebuggerUrl"], suppress_origin=True, timeout=12)
        try:
            with tempfile.TemporaryDirectory() as folder:
                invite = pathlib.Path(folder, "invite.txt")
                with open(pathlib.Path(folder, "events.log"), "w+", encoding="utf-8") as events:
                    host = subprocess.Popen([args.host, "-invite-file", str(invite)], stdout=events, stderr=events)
                    try:
                        for _ in range(200):
                            if invite.exists() or host.poll() is not None:
                                break
                            time.sleep(.1)
                        run(ws, adb, invite.read_text())
                        events.flush()
                        events.seek(0)
                        log = events.read()
                        print(log)
                        assert "input button button=0 down=true" in log
                        assert "input button button=0 down=false" in log
                        assert "input move" in log
                    except Exception:
                        events.flush()
                        events.seek(0)
                        print(events.read())
                        raise
                    finally:
                        host.terminate()
                        host.wait(8)
        finally:
            ws.close()
    finally:
        subprocess.run(adb + ["forward", "--remove", "tcp:" + port], check=True)


def run(ws, adb, invite):
    next_id = 0

    def cdp(method, params):
        nonlocal next_id
        next_id += 1
        ws.send(json.dumps({"id": next_id, "method": method, "params": params}))
        while True:
            message = json.loads(ws.recv())
            if message.get("id") == next_id:
                if "error" in message:
                    raise RuntimeError(message["error"])
                return message["result"]

    def js(expression):
        answer = cdp("Runtime.evaluate", {"expression": expression, "returnByValue": True, "awaitPromise": True})
        if "exceptionDetails" in answer:
            raise RuntimeError(answer["exceptionDetails"]["text"], answer["result"].get("description"))
        return answer["result"].get("value")

    print("WebView", js("navigator.userAgent"))
    print("H264", js("RTCRtpReceiver.getCapabilities('video').codecs.map(c=>c.mimeType).includes('video/H264')"))
    js("window.__lzOriginalRTC=window.RTCPeerConnection;window.RTCPeerConnection=class extends RTCPeerConnection{constructor(...args){super(...args);window.testPeer=this}}")
    try:
        exercise(js, cdp, adb, invite)
    finally:
        js("window.RTCPeerConnection=window.__lzOriginalRTC;delete window.__lzOriginalRTC;delete window.testPeer")


def exercise(js, cdp, adb, invite):
    for attempt in range(2):
        js("document.querySelector('#invite').value=" + json.dumps(invite) + ";document.querySelector('#connect').click()")
        status = None
        for _ in range(90):
            status = js("""(async()=>{const v=document.querySelector('video'),p=window.testPeer;
                const stats=p?[...(await p.getStats()).values()]:[];
                const i=stats.find(s=>s.type==='inbound-rtp'&&s.kind==='video');
                return {state:p?.connectionState, width:v?.videoWidth,height:v?.videoHeight,
                    frames:i?.framesDecoded,codec:stats.find(s=>s.id===i?.codecId)?.mimeType,
                    error:document.querySelector('#error')?.textContent};})()""")
            if status.get("frames", 0) >= 2 or status.get("error"):
                break
            time.sleep(.35)
        print("Stream", status)
        assert status.get("frames", 0) >= 2 and status["width"] == 640 and status["height"] == 360
        assert status["codec"].lower() == "video/h264"
        if attempt == 0:
            xy = js("""(()=>{const b=document.querySelector('video').getBoundingClientRect();
                  return [b.x+b.width*.5,b.y+b.height*.5];})()""")
            x, y = xy
            for phase, points in [("touchStart", [{"x": x, "y": y}]), ("touchEnd", []),
                                  ("touchStart", [{"x": x, "y": y}]), ("touchMove", [{"x": x+24, "y": y+3}]),
                                  ("touchMove", [{"x": x+42, "y": y+9}]), ("touchEnd", [])]:
                cdp("Input.dispatchTouchEvent", {"type": phase, "touchPoints": points})
                time.sleep(.08)
        subprocess.run(adb + ["shell", "input", "keyevent", "KEYCODE_BACK"], check=True)
        for _ in range(24):
            if js("document.querySelector('#remote').hidden"):
                break
            time.sleep(.1)
        assert js("document.querySelector('#remote').hidden"), "Android Back did not disconnect"
        time.sleep(.6)


if __name__ == "__main__":
    main()
