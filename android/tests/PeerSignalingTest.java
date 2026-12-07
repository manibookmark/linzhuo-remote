package net.linzhuo.android;

import com.sun.net.httpserver.HttpsConfigurator;
import com.sun.net.httpserver.HttpsServer;
import org.json.JSONObject;

import javax.net.ssl.KeyManagerFactory;
import javax.net.ssl.SSLContext;
import java.io.InputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.KeyStore;
import java.security.MessageDigest;
import java.security.PrivateKey;
import java.security.cert.X509Certificate;
import java.util.Base64;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;

// Run on JDK 17+ with an Android-compatible org.json jar on the classpath.
public class PeerSignalingTest {
    private static void assertTrue(boolean result, String message) {
        if (!result) throw new AssertionError(message);
    }

    public static void main(String[] args) throws Exception {
        exercise(false);
        exercise(true);
        System.out.println("Peer signaling TLS and invitation checks passed.");
    }

    private static void exercise(boolean expired) throws Exception {
        String pass = "test-only";
        Path dir = Files.createTempDirectory("linzhuo-signal-");
        Path key = dir.resolve("fixture.p12");
        HttpsServer server = null;
        try {
            String keytool = Path.of(System.getProperty("java.home"), "bin", "keytool").toString();
            Process proc = new ProcessBuilder(keytool, "-genkeypair", "-noprompt", "-alias", "host", "-keyalg", "EC",
                    "-groupname", "secp256r1", "-storetype", "PKCS12", "-keystore", key.toString(), "-storepass", pass,
                    "-dname", "CN=host", "-ext", "SAN=ip:127.0.0.1", "-startdate", expired ? "-10d" : "-1d",
                    "-validity", "5").inheritIO().start();
            assertTrue(proc.waitFor() == 0, "keytool");
            KeyStore store = KeyStore.getInstance("PKCS12");
            try (InputStream in = Files.newInputStream(key)) { store.load(in, pass.toCharArray()); }
            KeyManagerFactory managers = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm());
            managers.init(store, pass.toCharArray());
            SSLContext tls = SSLContext.getInstance("TLSv1.3");
            tls.init(managers.getKeyManagers(), null, null);
            String pin = java.util.HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(store.getCertificate("host").getEncoded()));
            String token = Base64.getUrlEncoder().withoutPadding().encodeToString(new byte[32]);
            AtomicInteger reached = new AtomicInteger();
            AtomicInteger nextStatus = new AtomicInteger(200);
            server = HttpsServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
            server.setHttpsConfigurator(new HttpsConfigurator(tls));
            server.createContext("/", exchange -> {
                reached.incrementAndGet();
                try {
                    assertTrue(("Bearer " + token).equals(exchange.getRequestHeaders().getFirst("Authorization")), "credential");
                    JSONObject data = new JSONObject(new String(exchange.getRequestBody().readAllBytes(), StandardCharsets.UTF_8));
                    assertTrue(!data.has("invite") && !data.has("viewerWidth"), "private fields forwarded");
                    if ("/connect".equals(exchange.getRequestURI().getPath())) {
                        assertTrue("1920x1080".equals(exchange.getRequestHeaders().getFirst("X-Linzhuo-Screen")), "screen size");
                        assertTrue("auto".equals(data.getString("preset")), "preset");
                        assertTrue("offer".equals(data.getJSONObject("offer").getString("type")), "offer");
                    } else {
                        assertTrue("/disconnect".equals(exchange.getRequestURI().getPath()) && "abc".equals(data.getString("session")), "disconnect");
                    }
                    byte[] response = "{\"session\":\"abc\"}".getBytes(StandardCharsets.UTF_8);
                    int status = nextStatus.get();
                    exchange.sendResponseHeaders(status, status == 204 ? -1 : response.length);
                    if (status != 204) exchange.getResponseBody().write(response);
                } catch (Exception e) { throw new AssertionError(e); }
                finally { exchange.close(); }
            });
            server.start();
            String invite = "lanremote://127.0.0.1:" + server.getAddress().getPort() + "?fp=" + pin + "&token=" + token;
            JSONObject request = new JSONObject().put("invite", invite).put("preset", "auto")
                    .put("viewerWidth", 1920).put("viewerHeight", 1080)
                    .put("offer", new JSONObject().put("type", "offer").put("sdp", "v=0"));
            PeerSignaling.Result first = PeerSignaling.post("/api/connect", request.toString());
            if (expired) {
                assertTrue(first.status == 502 && reached.get() == 0, "expired certificate received a request");
                return;
            }
            assertTrue(first.status == 200 && "abc".equals(new JSONObject(first.body).getString("session")), "connect " + first.body);
            nextStatus.set(204);
            assertTrue(PeerSignaling.post("/api/disconnect", new JSONObject().put("invite", invite).put("session", "abc").toString()).status == 204, "disconnect");
            nextStatus.set(409);
            assertTrue(PeerSignaling.post("/api/connect", request.toString()).status == 409, "host error");
            nextStatus.set(302);
            assertTrue(PeerSignaling.post("/api/connect", request.toString()).status == 502, "redirect");
            String wrongPin = (pin.charAt(0) == 'f' ? "e" : "f") + pin.substring(1);
            request.put("invite", invite.replace(pin, wrongPin));
            assertTrue(PeerSignaling.post("/api/connect", request.toString()).status == 502 && reached.get() == 4, "pin mismatch transmitted credential");
            for (String malformed : new String[]{invite.replace("127.0.0.1", "8.8.8.8"), invite + "&token=" + token,
                    invite.replace("127.0", "0127.0"), invite.replace("127.0.0.1", "example.com"), invite + "#frag",
                    invite.substring(0, invite.length() - 1) + "B"}) {
                request.put("invite", malformed);
                assertTrue(PeerSignaling.post("/api/connect", request.toString()).status == 400, "malformed invite");
            }
            assertTrue(PeerSignaling.post("/api/other", request.toString()).status == 404 && reached.get() == 4, "unknown route");
            nearby(server, invite, pin, wrongPin);
            androidHost(store, pass.toCharArray());
        } finally {
            if (server != null) server.stop(0);
            Files.deleteIfExists(key);
            Files.deleteIfExists(dir);
        }
    }

    private static void nearby(HttpsServer server, String invite, String pin, String wrongPin) throws Exception {
        AtomicReference<String> reply = new AtomicReference<>(invite);
        AtomicInteger status = new AtomicInteger(200);
        AtomicInteger requests = new AtomicInteger();
        server.createContext("/request", exchange -> {
            try {
                JSONObject data = new JSONObject(new String(exchange.getRequestBody().readAllBytes(), StandardCharsets.UTF_8));
                assertTrue(exchange.getRequestHeaders().getFirst("Authorization") == null, "approval sent credentials");
                assertTrue("测试手机".equals(data.getString("name")) && data.length() == 1, "requester name");
                requests.incrementAndGet();
                byte[] body = new JSONObject().put("invite", reply.get()).toString().getBytes(StandardCharsets.UTF_8);
                exchange.sendResponseHeaders(status.get(), body.length);
                exchange.getResponseBody().write(body);
            } catch (org.json.JSONException invalid) { throw new AssertionError(invalid); }
            finally { exchange.close(); }
        });
        int port = server.getAddress().getPort();
        PeerSignaling.Result result = new NearbyClient().request("127.0.0.1", port, pin, "测试手机");
        assertTrue(result.status == 200 && invite.equals(new JSONObject(result.body).getString("invite")), "nearby grant");
        reply.set(invite.replace(pin, wrongPin));
        assertTrue(new NearbyClient().request("127.0.0.1", port, pin, "测试手机").status == 502, "returned pin mismatch");
        reply.set(invite.replace("127.0.0.1", "192.168.77.2"));
        assertTrue(new NearbyClient().request("127.0.0.1", port, pin, "测试手机").status == 502, "returned address mismatch");
        status.set(403);
        assertTrue(new NearbyClient().request("127.0.0.1", port, pin, "测试手机").status == 403, "denied nearby request");
        assertTrue(new NearbyClient().request("127.0.0.1", port, wrongPin, "测试手机").status == 502, "wrong discovered pin");
        NearbyClient cancelled = new NearbyClient();
        cancelled.cancel();
        assertTrue(cancelled.request("127.0.0.1", port, pin, "测试手机").status == 499, "cancelled approval");
        assertTrue(requests.get() == 4, "unexpected nearby network requests");
    }

    private static void androidHost(KeyStore fixture, char[] pass) throws Exception {
        AtomicReference<String> current = new AtomicReference<>();
        AtomicInteger connected = new AtomicInteger();
        AtomicInteger disconnected = new AtomicInteger();
        AndroidHostServer.Handler handler = new AndroidHostServer.Handler() {
            @Override public String connect(String session, String offer) throws Exception {
                assertTrue("offer".equals(new JSONObject(offer).getString("type")), "host offer");
                current.set(session);
                connected.incrementAndGet();
                return "{\"type\":\"answer\",\"sdp\":\"v=0\"}";
            }
            @Override public void disconnect(String session) {
                assertTrue(session.equals(current.getAndSet(null)), "wrong session removed");
                disconnected.incrementAndGet();
            }
        };
        JSONObject request = new JSONObject().put("preset", "auto").put("offer", new JSONObject().put("type", "offer").put("sdp", "v=0"));
        String invite;
        try (AndroidHostServer host = new AndroidHostServer("127.0.0.1", handler, (PrivateKey) fixture.getKey("host", pass),
                (X509Certificate) fixture.getCertificate("host"), null)) {
            invite = host.invite();
            String invalidToken = Base64.getUrlEncoder().withoutPadding().encodeToString(new byte[32]);
            request.put("invite", invite.substring(0, invite.indexOf("&token=") + 7) + invalidToken);
            assertTrue(PeerSignaling.post("/api/connect", request.toString()).status == 403 && connected.get() == 0, "missing authorization");
            request.put("invite", invite);
            PeerSignaling.Result result = PeerSignaling.post("/api/connect", request.toString());
            assertTrue(result.status == 200, "host failed " + result.body);
            String first = new JSONObject(result.body).getString("session");
            assertTrue(first.equals(current.get()), "host session");
            assertTrue(PeerSignaling.post("/api/connect", request.toString()).status == 409 && connected.get() == 1, "concurrent peer");
            JSONObject leave = new JSONObject().put("invite", invite).put("session", "stale");
            assertTrue(PeerSignaling.post("/api/disconnect", leave.toString()).status == 204 && disconnected.get() == 0, "stale disconnect");
            leave.put("session", first);
            assertTrue(PeerSignaling.post("/api/disconnect", leave.toString()).status == 204 && disconnected.get() == 1, "disconnect current");
            result = PeerSignaling.post("/api/connect", request.toString());
            assertTrue(result.status == 200 && connected.get() == 2, "reconnect");
            String second = current.getAndSet(null);
            host.closeSession(second);
            assertTrue(PeerSignaling.post("/api/connect", request.toString()).status == 200 && connected.get() == 3, "WebRTC released slot");
            host.closeSession(second);
            assertTrue(PeerSignaling.post("/api/connect", request.toString()).status == 409, "old media callback affected new session");
        }
        assertTrue(disconnected.get() == 2 && current.get() == null, "sharing stop releases media");
        assertTrue(PeerSignaling.post("/api/connect", request.toString()).status == 502, "revoked host still reachable");
    }
}
