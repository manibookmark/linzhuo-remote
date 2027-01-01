package net.linzhuo.android;

import org.json.JSONObject;
import java.net.InetAddress;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Arrays;
import java.util.Locale;

public final class NearbyDiscoveryTest {
    private static final String PIN = "Ab".repeat(32);
    private static final String IP = "192.168.4.67";
    private static final String ANNOUNCEMENT = "{\"protocol\":\"lanremote\",\"version\":1,\"name\":\" 局域网主机 \",\"fingerprint\":\"" +
            PIN + "\",\"port\":48731,\"address\":\"203.0.113.9:1\",\"mac\":\"12:34:56:78:9A:BC\"}";

    private static void check(boolean ok, String message) {
        if (!ok) throw new AssertionError(message);
    }

    private static NearbyDiscovery.Device read(String message, String source) throws Exception {
        byte[] data = message.getBytes(StandardCharsets.UTF_8);
        return NearbyDiscovery.decode(data, data.length, InetAddress.getByName(source));
    }

    public static void main(String[] args) throws Exception {
        NearbyDiscovery.Device d = read(ANNOUNCEMENT, IP);
        check(d != null && d.name.equals("局域网主机") && d.ip.equals(IP) && d.port == 48731 &&
                d.id.equals(PIN.toLowerCase(Locale.ROOT)) && d.mac.equals("12:34:56:78:9a:bc"), "desktop announcement");
        check(d.address.equals(IP + ":48731"), "signaling address must come from the datagram source");
        JSONObject wire = new JSONObject(new String(NearbyDiscovery.encode(d), StandardCharsets.UTF_8));
        check(wire.length() == 6 && wire.getString("protocol").equals("lanremote") && wire.getInt("version") == 1 &&
                wire.getString("name").equals(d.name) && wire.getString("fingerprint").equals(d.id) &&
                wire.getInt("port") == d.port && wire.getString("os").equals("android"),
                "only public discovery fields including os may be advertised");
        NearbyDiscovery.Device versioned = new NearbyDiscovery.Device(d.id, d.name, d.ip, d.port, "", 0, "android", "0.4.1");
        JSONObject versionedWire = new JSONObject(new String(NearbyDiscovery.encode(versioned), StandardCharsets.UTF_8));
        check(versionedWire.length() == 7 && versionedWire.getString("os").equals("android") &&
                versionedWire.getString("appVersion").equals("0.4.1"), "android versioned announcement");
        NearbyDiscovery.Device decodedAndroid = read(versionedWire.toString(), IP);
        check(decodedAndroid != null && decodedAndroid.os.equals("android") && decodedAndroid.appVersion.equals("0.4.1"),
                "android os/version roundtrip");
        check(!d.json().has("fingerprint") && d.json().getString("id").equals(d.id), "UI shape");
        if (args.length == 1 && args[0].equals("emit")) {
            System.out.write(NearbyDiscovery.encode(d));
            return;
        }
        if (args.length == 2 && args[0].equals("accept")) {
            byte[] packet = Files.readAllBytes(Path.of(args[1]));
            NearbyDiscovery.Device go = NearbyDiscovery.decode(packet, packet.length, InetAddress.getByName(IP));
            check(go != null && go.id.equals(d.id) && go.port == d.port && go.name.equals(d.name), "Go wire sample");
            System.out.println("Android accepted the Go announcement.");
            return;
        }
        for (String bad : new String[]{
                ANNOUNCEMENT.replace("lanremote", "other"), ANNOUNCEMENT.replace("\"version\":1", "\"version\":2"),
                ANNOUNCEMENT.replace("\"version\":1", "\"version\":\"1\""), ANNOUNCEMENT.replace("48731", "65536"),
                ANNOUNCEMENT.replace("48731", "0"), ANNOUNCEMENT.replace("48731", "\"48731\""),
                ANNOUNCEMENT.replace(PIN, "x".repeat(64)), ANNOUNCEMENT.replace("局域网主机", ""),
                ANNOUNCEMENT.replace("局域网主机", "a".repeat(65)), ANNOUNCEMENT.replace("局域网主机", "主\\n机"),
                ANNOUNCEMENT.replace("局域网主机", "主\u200B机"), ANNOUNCEMENT + "{}",
                ANNOUNCEMENT + " ".repeat(NearbyDiscovery.MAX_PACKET)}) {
            check(read(bad, IP) == null, "bad announcement accepted");
        }
        byte[] malformed = ANNOUNCEMENT.getBytes(StandardCharsets.UTF_8);
        malformed[malformed.length - 2] = (byte)0xff;
        check(NearbyDiscovery.decode(malformed, malformed.length, InetAddress.getByName(IP)) == null, "malformed UTF-8");
        for (String excluded : Arrays.asList("8.8.8.8", "127.0.0.1", "::1", "172.32.0.1")) {
            check(read(ANNOUNCEMENT, excluded) == null, "public or loopback source");
        }
        check(read(ANNOUNCEMENT.replace("12:34:56:78:9A:BC", "FF:FF:FF:FF:FF:FF"), IP).mac.isEmpty(), "invalid MAC");
        NearbyDiscovery.Subnet subnet = new NearbyDiscovery.Subnet(null, 0xc0a80442, 26, true); // .66/26
        check(subnet.broadcast == 0xc0a8047f && subnet.includes(0xc0a80443), "directed broadcast");
        for (int illegal : new int[]{0xc0a80402, 0xc0a80440, 0xc0a80442, 0xc0a8047f}) {
            check(!subnet.includes(illegal), "out-of-scope, network, self or broadcast");
        }
        NearbyDiscovery.Peers peers = new NearbyDiscovery.Peers();
        check(peers.update(d, 1000), "first sighting");
        check(!peers.update(d, 2000), "unchanged refresh should not redraw");
        check(!peers.expire(15999) && peers.expire(16000), "expire exactly 14s after the most recent beacon");
        for (int i = 0; i < 65; i++) {
            peers.update(new NearbyDiscovery.Device(Integer.toString(i), "Device", IP, 1, ""), 20000);
        }
        check(peers.entries.size() == 64 && !peers.entries.containsKey("64"), "bounded registry");
        check(peers.update(d, 34000) && peers.entries.size() == 1, "new devices after expiry");
        System.out.println("Nearby discovery protocol, subnet filters and TTL passed.");
    }
}
