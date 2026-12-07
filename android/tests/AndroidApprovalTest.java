package net.linzhuo.android;

import org.json.JSONObject;
import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLSocket;
import javax.net.ssl.TrustManagerFactory;
import java.io.*;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.security.KeyStore;
import java.security.PrivateKey;
import java.security.cert.X509Certificate;
import java.util.concurrent.*;

/** Run on JDK 17+ with android.jar and an Android-compatible org.json implementation. */
public final class AndroidApprovalTest {
    private static final String REQUEST = "{\"name\":\"附近电脑\"}";
    private static final String OFFER = "{\"offer\":{\"type\":\"offer\",\"sdp\":\"v=0\"}}";
    private static final ExecutorService peer = Executors.newSingleThreadExecutor();
    private static SSLContext tls;

    private static void require(boolean value, String message) { if (!value) throw new AssertionError(message); }

    private static String post(AndroidHostServer host, String path, String json, String token, int expected) throws Exception {
        HttpsURLConnection c = (HttpsURLConnection)new URL("https://" + host.address() + path).openConnection(Proxy.NO_PROXY);
        try {
            c.setSSLSocketFactory(tls.getSocketFactory());
            c.setRequestMethod("POST"); c.setDoOutput(true);
            c.setReadTimeout(25000); c.setConnectTimeout(3000);
            c.setRequestProperty("Content-Type", "application/json");
            c.setRequestProperty("Connection", "close");
            if (token != null) c.setRequestProperty("Authorization", "Bearer " + token);
            try (OutputStream out = c.getOutputStream()) { out.write(json.getBytes(StandardCharsets.UTF_8)); }
            int result = c.getResponseCode();
            require(result == expected, path + " returned " + result + ", expected " + expected);
            if (result != 200) return "";
            try (InputStream in = c.getInputStream()) { return new String(in.readAllBytes(), StandardCharsets.UTF_8); }
        } finally { c.disconnect(); }
    }

    private static JSONObject pending(AndroidHostServer server) throws Exception {
        for (int i = 0; i < 100; i++) {
            JSONObject p = server.pendingRequest();
            if (p != null) return p;
            Thread.sleep(20);
        }
        throw new AssertionError("No local consent prompt");
    }

    private static Future<String> request(AndroidHostServer server, int status) {
        return peer.submit(() -> post(server, "/request", REQUEST, null, status));
    }

    private static void otherSourceDenied(AndroidHostServer server, String path, String body, String grant) throws Exception {
        String[] endpoint = server.address().split(":");
        try (SSLSocket other = (SSLSocket)tls.getSocketFactory().createSocket()) {
            other.bind(new InetSocketAddress("127.0.0.2", 0));
            other.connect(new InetSocketAddress(endpoint[0], Integer.parseInt(endpoint[1])), 3000);
            other.setSoTimeout(3000);
            String wire = "POST " + path + " HTTP/1.1\r\nHost: " + server.address() + "\r\nContent-Type: application/json\r\n"
                    + "Authorization: Bearer " + grant + "\r\nContent-Length: " + body.length() + "\r\n\r\n" + body;
            other.getOutputStream().write(wire.getBytes(StandardCharsets.US_ASCII));
            String status = new BufferedReader(new InputStreamReader(other.getInputStream(), StandardCharsets.US_ASCII)).readLine();
            require(status != null && status.startsWith("HTTP/1.1 403 "), path + " accepted a grant from a different source");
        }
    }

    private static String allow(AndroidHostServer server) throws Exception {
        Future<String> reply = request(server, 200);
        JSONObject p = pending(server);
        require(p.getString("name").equals("附近电脑") && p.getString("address").equals("127.0.0.1"), "source in prompt");
        require(!server.approve("stale", true), "stale approval accepted");
        require(server.approve(p.getString("id"), true), "approval failed");
        String invite = new JSONObject(reply.get(3, TimeUnit.SECONDS)).getString("invite");
        String prefix = "lanremote://" + server.address() + "?fp=" + server.fingerprint() + "&token=";
        require(invite.startsWith(prefix) && !invite.equals(server.invite()), "returned identity or secret is incorrect");
        return invite.substring(prefix.length());
    }

    private static void check(AndroidHostServer server) throws Exception {
        post(server, "/request", "{\"name\":\"wrong\\u202ename\"}", null, 400);
        Future<String> denied = request(server, 403);
        JSONObject first = pending(server);
        post(server, "/request", REQUEST, null, 409);
        require(server.approve(first.getString("id"), false), "denial failed");
        denied.get(3, TimeUnit.SECONDS);
        require(!server.approve(first.getString("id"), true), "denied prompt remained active");

        String[] target = server.address().split(":");
        try (SSLSocket cancel = (SSLSocket)tls.getSocketFactory().createSocket(target[0], Integer.parseInt(target[1]))) {
            byte[] body = REQUEST.getBytes(StandardCharsets.UTF_8);
            String headers = "POST /request HTTP/1.1\r\nHost: " + server.address() + "\r\nContent-Type: application/json\r\nContent-Length: " + body.length + "\r\n\r\n";
            cancel.getOutputStream().write(headers.getBytes(StandardCharsets.US_ASCII));
            cancel.getOutputStream().write(body);
            cancel.getOutputStream().flush();
            pending(server);
        }
        for (int i = 0; i < 100 && server.pendingRequest() != null; i++) Thread.sleep(20);
        require(server.pendingRequest() == null, "disconnected requester still pending");

        String grant = allow(server);
        post(server, "/request", REQUEST, null, 409);
        otherSourceDenied(server, "/connect", OFFER, grant);
        String id = new JSONObject(post(server, "/connect", OFFER, grant, 200)).getString("session");
        post(server, "/request", REQUEST, null, 409);
        String leave = new JSONObject().put("session", id).toString();
        otherSourceDenied(server, "/disconnect", leave, grant);
        post(server, "/disconnect", leave, grant, 204);
        post(server, "/connect", OFFER, grant, 403);
        post(server, "/disconnect", leave, grant, 403);

        Future<String> occupied = request(server, 409);
        JSONObject waiting = pending(server);
        String manual = server.invite().substring(server.invite().indexOf("&token=") + 7);
        String manualID = new JSONObject(post(server, "/connect", OFFER, manual, 200)).getString("session");
        occupied.get(3, TimeUnit.SECONDS);
        require(!server.approve(waiting.getString("id"), true), "manual viewer left a pending approval");
        post(server, "/disconnect", new JSONObject().put("session", manualID).toString(), manual, 204);

        String expired = allow(server);
        Thread.sleep(15100);
        post(server, "/connect", OFFER, expired, 403);
        Future<String> timedOut = request(server, 408);
        String staleID = pending(server).getString("id");
        timedOut.get(24, TimeUnit.SECONDS);
        require(!server.approve(staleID, true), "timed-out approval accepted");
    }

    public static void main(String[] args) throws Exception {
        Path dir = Files.createTempDirectory("linzhuo-approval-test");
        Path key = dir.resolve("host.p12");
        char[] pass = "test-only".toCharArray();
        try {
            Process gen = new ProcessBuilder(Path.of(System.getProperty("java.home"), "bin", "keytool").toString(),
                    "-genkeypair","-noprompt","-alias","host","-keyalg","EC","-groupname","secp256r1","-storetype","PKCS12",
                    "-keystore",key.toString(),"-storepass","test-only","-dname","CN=host","-ext","SAN=ip:127.0.0.1").start();
            require(gen.waitFor() == 0, "cannot create temporary test certificate");
            KeyStore store = KeyStore.getInstance("PKCS12");
            try (InputStream in = Files.newInputStream(key)) { store.load(in, pass); }
            TrustManagerFactory trust = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm());
            trust.init(store);
            tls = SSLContext.getInstance("TLSv1.3");
            tls.init(null, trust.getTrustManagers(), null);
            AndroidHostServer.Handler handler = new AndroidHostServer.Handler() {
                public String connect(String s, String offer) { return "{\"type\":\"answer\",\"sdp\":\"v=0\"}"; }
                public void disconnect(String s) {}
            };
            try (AndroidHostServer server = new AndroidHostServer("127.0.0.1", handler, (PrivateKey)store.getKey("host",pass),
                    (X509Certificate)store.getCertificate("host"), null)) { check(server); }
            System.out.println("Nearby request, consent, cancellation, timeouts and one-use session credentials passed.");
        } finally {
            peer.shutdownNow();
            Files.deleteIfExists(key);
            Files.deleteIfExists(dir);
        }
    }
}
