package org.webrtc;

import android.media.MediaCodecInfo;
import android.media.MediaCodecList;
import android.media.MediaFormat;
import android.util.Log;

import java.util.Arrays;

/** Keeps the bundled WebRTC encoders and adds platform software AVC where baseline H.264 is missing.
 * This class intentionally lives next to the pinned AAR's package-private MediaCodec adapter. */
public final class PhoneVideoEncoderFactory extends DefaultVideoEncoderFactory {
    private final VideoCodecInfo[] advertised;
    private String softwareName;
    private Integer yuvFormat;

    public PhoneVideoEncoderFactory(EglBase.Context context) {
        super(context, true, true);
        VideoCodecInfo[] defaults = super.getSupportedCodecs();
        for (VideoCodecInfo codec : defaults) {
            if (isBaseline(codec)) {
                advertised = defaults;
                return;
            }
        }
        for (MediaCodecInfo codec : new MediaCodecList(MediaCodecList.REGULAR_CODECS).getCodecInfos()) {
            if (!codec.isEncoder() || codec.isAlias() || !codec.isSoftwareOnly()
                    || !MediaCodecUtils.codecSupportsType(codec, VideoCodecMimeType.H264)) continue;
            try {
                MediaCodecInfo.CodecCapabilities caps = codec.getCapabilitiesForType(MediaFormat.MIMETYPE_VIDEO_AVC);
                Integer format = MediaCodecUtils.selectColorFormat(MediaCodecUtils.ENCODER_COLOR_FORMATS, caps);
                if (format == null) continue;
                softwareName = codec.getName();
                yuvFormat = format;
                break;
            } catch (IllegalArgumentException ignored) {
                // Some vendors advertise a MIME type with unavailable capabilities.
            }
        }
        if (softwareName == null) {
            advertised = defaults;
        } else {
            advertised = Arrays.copyOf(defaults, defaults.length + 1);
            advertised[defaults.length] = H264Utils.DEFAULT_H264_BASELINE_PROFILE_CODEC;
            Log.i("Linzhuo", "Platform software H.264 available: " + softwareName);
        }
    }

    private static boolean isBaseline(VideoCodecInfo codec) {
        return "H264".equalsIgnoreCase(codec.name)
                && H264Utils.isSameH264Profile(codec.params, H264Utils.DEFAULT_H264_BASELINE_PROFILE_CODEC.params)
                && "1".equals(codec.params.get("packetization-mode"));
    }

    @Override public VideoCodecInfo[] getSupportedCodecs() {
        return advertised.clone();
    }

    @Override public VideoEncoder createEncoder(VideoCodecInfo codec) {
        if (softwareName == null || !isBaseline(codec)) return super.createEncoder(codec);
        Log.i("Linzhuo", "Using platform software H.264 encoder: " + softwareName);
        // Byte-buffer mode uses WebRTC's existing texture-to-I420 conversion. Software AVC
        // does not require an EGL input surface or a device-specific hardware color format.
        return new HardwareVideoEncoder(new MediaCodecWrapperFactoryImpl(), softwareName, VideoCodecMimeType.H264,
                null, yuvFormat, codec.params, 2, 0, new BaseBitrateAdjuster(), null) {
            @Override public boolean isHardwareEncoder() { return false; }
        };
    }
}
