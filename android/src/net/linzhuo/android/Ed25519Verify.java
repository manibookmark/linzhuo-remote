package net.linzhuo.android;

import java.math.BigInteger;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.Arrays;
import java.util.Base64;

/** Pure-Java RFC 8032 Ed25519 signature verifier compatible with Android API 29+. */
final class Ed25519Verify {
    static final String OFFICIAL_PUBLIC_KEY_B64 = "7HzmhT46zRLVvVaLSyDqEh26YB3S+4AxDzEuhc/THR4=";

    private static final BigInteger P = BigInteger.ONE.shiftLeft(255).subtract(BigInteger.valueOf(19));
    private static final BigInteger L = BigInteger.ONE.shiftLeft(252)
            .add(new BigInteger("27742317777372353535851937790883648493"));
    private static final BigInteger TWO = BigInteger.valueOf(2);
    private static final BigInteger D = BigInteger.valueOf(-121665)
            .multiply(BigInteger.valueOf(121666).modInverse(P)).mod(P);
    private static final BigInteger TWO_D = D.shiftLeft(1).mod(P);
    private static final BigInteger I = TWO.modPow(P.subtract(BigInteger.ONE).shiftRight(2), P);
    private static final BigInteger P_PLUS_3_DIV_8 = P.add(BigInteger.valueOf(3)).shiftRight(3);
    private static final Point IDENTITY = new Point(BigInteger.ZERO, BigInteger.ONE, BigInteger.ONE, BigInteger.ZERO);
    private static final Point BASE = buildBasePoint();

    private Ed25519Verify() {}

    private static final class Point {
        final BigInteger x, y, z, t;

        Point(BigInteger x, BigInteger y, BigInteger z, BigInteger t) {
            this.x = x;
            this.y = y;
            this.z = z;
            this.t = t;
        }
    }

    private static Point buildBasePoint() {
        BigInteger by = BigInteger.valueOf(4).multiply(BigInteger.valueOf(5).modInverse(P)).mod(P);
        BigInteger bx = recoverX(by, false);
        if (bx == null) throw new IllegalStateException("Ed25519 base point invalid");
        return new Point(bx, by, BigInteger.ONE, bx.multiply(by).mod(P));
    }

    static boolean verifyBase64(String publicKeyB64, byte[] message, String signatureB64) {
        if (publicKeyB64 == null || signatureB64 == null || message == null) return false;
        try {
            byte[] pub = Base64.getDecoder().decode(publicKeyB64.trim());
            byte[] sig = Base64.getDecoder().decode(signatureB64.trim());
            return verify(pub, message, sig);
        } catch (IllegalArgumentException invalid) {
            return false;
        }
    }

    static boolean verify(byte[] publicKey, byte[] message, byte[] signature) {
        if (publicKey == null || publicKey.length != 32
                || signature == null || signature.length != 64
                || message == null) {
            return false;
        }
        Point a = decodePoint(publicKey);
        if (a == null) return false;
        byte[] rBytes = Arrays.copyOfRange(signature, 0, 32);
        Point r = decodePoint(rBytes);
        if (r == null) return false;
        BigInteger s = decodeLittleEndian(signature, 32, 32);
        if (s.compareTo(L) >= 0) return false;

        byte[] digest;
        try {
            MessageDigest sha512 = MessageDigest.getInstance("SHA-512");
            sha512.update(rBytes);
            sha512.update(publicKey);
            sha512.update(message);
            digest = sha512.digest();
        } catch (NoSuchAlgorithmException impossible) {
            return false;
        }
        BigInteger k = decodeLittleEndian(digest, 0, digest.length).mod(L);
        Point lhs = mul8(scalarMult(BASE, s));
        Point rhs = mul8(add(r, scalarMult(a, k)));
        return pointEquals(lhs, rhs);
    }

    private static BigInteger decodeLittleEndian(byte[] data, int offset, int length) {
        byte[] be = new byte[length];
        for (int i = 0; i < length; i++) {
            be[length - 1 - i] = data[offset + i];
        }
        return new BigInteger(1, be);
    }

    private static Point decodePoint(byte[] encoded) {
        if (encoded == null || encoded.length != 32) return null;
        boolean sign = (encoded[31] & 0x80) != 0;
        byte[] copy = encoded.clone();
        copy[31] &= 0x7f;
        BigInteger y = decodeLittleEndian(copy, 0, 32);
        if (y.compareTo(P) >= 0) return null;
        BigInteger x = recoverX(y, sign);
        if (x == null) return null;
        return new Point(x, y, BigInteger.ONE, x.multiply(y).mod(P));
    }

    private static BigInteger recoverX(BigInteger y, boolean sign) {
        BigInteger y2 = y.multiply(y).mod(P);
        BigInteger u = y2.subtract(BigInteger.ONE).mod(P);
        BigInteger v = D.multiply(y2).add(BigInteger.ONE).mod(P);
        if (v.signum() == 0) return null;
        BigInteger x2 = u.multiply(v.modInverse(P)).mod(P);
        if (x2.signum() == 0) {
            return sign ? null : BigInteger.ZERO;
        }
        BigInteger x = x2.modPow(P_PLUS_3_DIV_8, P);
        if (!x.multiply(x).subtract(x2).mod(P).equals(BigInteger.ZERO)) {
            x = x.multiply(I).mod(P);
        }
        if (!x.multiply(x).subtract(x2).mod(P).equals(BigInteger.ZERO)) {
            return null;
        }
        if (x.testBit(0) != sign) {
            x = P.subtract(x);
        }
        return x;
    }

    private static Point add(Point p1, Point p2) {
        BigInteger a = p1.y.subtract(p1.x).multiply(p2.y.subtract(p2.x)).mod(P);
        BigInteger b = p1.y.add(p1.x).multiply(p2.y.add(p2.x)).mod(P);
        BigInteger c = p1.t.multiply(TWO_D).mod(P).multiply(p2.t).mod(P);
        BigInteger d = p1.z.shiftLeft(1).multiply(p2.z).mod(P);
        BigInteger e = b.subtract(a).mod(P);
        BigInteger f = d.subtract(c).mod(P);
        BigInteger g = d.add(c).mod(P);
        BigInteger h = b.add(a).mod(P);
        return new Point(
                e.multiply(f).mod(P),
                g.multiply(h).mod(P),
                f.multiply(g).mod(P),
                e.multiply(h).mod(P));
    }

    private static Point scalarMult(Point p, BigInteger scalar) {
        Point result = IDENTITY;
        Point cur = p;
        for (int i = 0, bits = scalar.bitLength(); i < bits; i++) {
            if (scalar.testBit(i)) {
                result = add(result, cur);
            }
            cur = add(cur, cur);
        }
        return result;
    }

    private static Point mul8(Point p) {
        Point p2 = add(p, p);
        Point p4 = add(p2, p2);
        return add(p4, p4);
    }

    private static boolean pointEquals(Point p1, Point p2) {
        BigInteger xDiff = p1.x.multiply(p2.z).subtract(p2.x.multiply(p1.z)).mod(P);
        BigInteger yDiff = p1.y.multiply(p2.z).subtract(p2.y.multiply(p1.z)).mod(P);
        return xDiff.signum() == 0 && yDiff.signum() == 0;
    }
}
