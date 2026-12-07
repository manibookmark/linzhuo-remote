//go:build darwin && cgo

package capture

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework CoreMedia -framework CoreVideo -framework CoreGraphics -framework CoreAudio -framework VideoToolbox -framework Foundation

#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <CoreGraphics/CoreGraphics.h>
#import <CoreAudio/CoreAudio.h>
#import <VideoToolbox/VideoToolbox.h>
#import <Foundation/Foundation.h>
#include <dlfcn.h>
#include <errno.h>
#include <math.h>
#include <pthread.h>
#include <stdatomic.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static int sckWriteAll(int fd, const uint8_t *buf, size_t len) {
    size_t sent = 0;
    while (sent < len) {
        ssize_t n = write(fd, buf + sent, len - sent);
        if (n > 0) {
            sent += (size_t)n;
            continue;
        }
        if (n < 0 && errno == EINTR) {
            continue;
        }
        // EPIPE is expected when Go closes the reader during teardown.
        return -1;
    }
    return 0;
}

static inline void putBE16(uint8_t *dst, uint16_t v) {
    dst[0] = (uint8_t)(v >> 8);
    dst[1] = (uint8_t)(v & 0xff);
}

static inline void putBE32(uint8_t *dst, uint32_t v) {
    dst[0] = (uint8_t)(v >> 24);
    dst[1] = (uint8_t)((v >> 16) & 0xff);
    dst[2] = (uint8_t)((v >> 8) & 0xff);
    dst[3] = (uint8_t)(v & 0xff);
}

// Load ScreenCaptureKit dynamically so the Universal binary stays compatible
// with macOS 12.0-12.2 (including older Intel Macs) without a load-time dylib
// dependency on ScreenCaptureKit.framework (introduced in macOS 12.3).
static void *g_sckHandle = NULL;
static int g_sckLoaded = 0;

static int ensureSCKLoaded(void) {
    static dispatch_once_t onceToken;
    dispatch_once(&onceToken, ^{
        g_sckHandle = dlopen("/System/Library/Frameworks/ScreenCaptureKit.framework/ScreenCaptureKit", RTLD_LAZY | RTLD_LOCAL);
        if (g_sckHandle != NULL &&
            NSClassFromString(@"SCStream") != nil &&
            NSClassFromString(@"SCShareableContent") != nil &&
            NSClassFromString(@"SCContentFilter") != nil &&
            NSClassFromString(@"SCStreamConfiguration") != nil) {
            g_sckLoaded = 1;
        }
    });
    return g_sckLoaded;
}

static NSString *sckFrameInfoStatusKey(void) {
    static NSString *cachedKey = nil;
    static dispatch_once_t onceToken;
    dispatch_once(&onceToken, ^{
        if (ensureSCKLoaded() && g_sckHandle != NULL) {
            NSString * __unsafe_unretained *sym = (NSString * __unsafe_unretained *)dlsym(g_sckHandle, "SCStreamFrameInfoStatus");
            if (sym && *sym) {
                cachedKey = *sym;
            }
        }
        if (!cachedKey) {
            cachedKey = @"SCStreamFrameInfoStatus";
        }
    });
    return cachedKey;
}

static int linzhuoSCKVideoSupported(void) {
    if (@available(macOS 12.3, *)) {
        return ensureSCKLoaded();
    }
    return 0;
}

static int linzhuoSCKAudioSupported(void) {
    if (@available(macOS 13.0, *)) {
        return ensureSCKLoaded();
    }
    return 0;
}

static const int sckMinimumBitrateKbps = 500;

static OSStatus linzhuoVTSetAverageBitrate(VTCompressionSessionRef session, int kbps) {
    int64_t bitsPerSecond = (int64_t)kbps * 1000LL;
    return VTSessionSetProperty(session, kVTCompressionPropertyKey_AverageBitRate,
                                (__bridge CFNumberRef)@(bitsPerSecond));
}

static OSStatus linzhuoVTSetDataRateLimit(VTCompressionSessionRef session, int kbps) {
    int64_t bytesPerSecond = (int64_t)kbps * 1000LL / 8LL * 5LL / 4LL;
    return VTSessionSetProperty(session, kVTCompressionPropertyKey_DataRateLimits,
                                (__bridge CFArrayRef)@[ @(bytesPerSecond), @(1.0) ]);
}

API_AVAILABLE(macos(12.3))
@interface LinzhuoSCKSession : NSObject <SCStreamOutput, SCStreamDelegate> {
@public
    _Atomic int _stopped;
    pthread_mutex_t _writeLock;
    int _pipeFD;
    VTCompressionSessionRef _vtSession;
    CVPixelBufferRef _lastPixelBuf;
    uint64_t _frameCount;
    uint64_t _lastFrameMs;
    int64_t _lastPTS90k;
    int _targetFPS;
    int _bitrateKbps;
    uint8_t *_copyBuf;
    size_t _copyCap;
}
@property (nonatomic, strong) SCStream *stream;
@property (nonatomic, strong) dispatch_queue_t sampleQueue;
@property (nonatomic, strong) dispatch_source_t heartbeat;
@property (nonatomic, assign) int audioOnly;
@property (nonatomic, assign) float *interleaveBuf;
@property (nonatomic, assign) size_t interleaveCap;
- (void)stopAndClose;
- (void)encodePixelBuffer:(CVPixelBufferRef)img forceKey:(BOOL)forceKey;
@end

static void linzhuoVTOutputCallback(
    void *outputCallbackRefCon,
    void *sourceFrameRefCon,
    OSStatus status,
    VTEncodeInfoFlags infoFlags,
    CMSampleBufferRef sampleBuffer
) {
    (void)sourceFrameRefCon;
    (void)infoFlags;
    if (status != noErr || !sampleBuffer || !CMSampleBufferDataIsReady(sampleBuffer)) {
        return;
    }
    LinzhuoSCKSession *sess = (__bridge LinzhuoSCKSession *)outputCallbackRefCon;
    if (!sess || atomic_load(&sess->_stopped)) {
        return;
    }

    // Determine whether this encoded sample is an IDR keyframe.
    BOOL isKey = YES;
    CFArrayRef att = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, false);
    if (att && CFArrayGetCount(att) > 0) {
        CFDictionaryRef dict = (CFDictionaryRef)CFArrayGetValueAtIndex(att, 0);
        if (dict && CFDictionaryContainsKey(dict, kCMSampleAttachmentKey_NotSync)) {
            CFBooleanRef notSync = (CFBooleanRef)CFDictionaryGetValue(dict, kCMSampleAttachmentKey_NotSync);
            if (notSync == kCFBooleanTrue) {
                isKey = NO;
            }
        }
    }

    // Extract SPS/PPS parameter sets on keyframes and discover AVCC NAL length size.
    int nalLenSize = 4;
    uint8_t paramBuf[1024];
    size_t paramLen = 0;
    CMFormatDescriptionRef fmt = CMSampleBufferGetFormatDescription(sampleBuffer);
    if (fmt) {
        size_t psCount = 0;
        int hdrLen = 4;
        if (CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, 0, NULL, NULL, &psCount, &hdrLen) == noErr) {
            if (hdrLen >= 1 && hdrLen <= 4) {
                nalLenSize = hdrLen;
            }
            if (isKey) {
                for (size_t i = 0; i < psCount; i++) {
                    const uint8_t *psPtr = NULL;
                    size_t psSize = 0;
                    if (CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, i, &psPtr, &psSize, NULL, NULL) == noErr &&
                        psPtr && psSize > 0 && psSize <= 0xffff && paramLen + 2 + psSize <= sizeof(paramBuf)) {
                        putBE16(paramBuf + paramLen, (uint16_t)psSize);
                        memcpy(paramBuf + paramLen + 2, psPtr, psSize);
                        paramLen += 2 + psSize;
                    }
                }
            }
        }
    }

    CMBlockBufferRef block = CMSampleBufferGetDataBuffer(sampleBuffer);
    if (!block) {
        return;
    }
    size_t totalLen = CMBlockBufferGetDataLength(block);
    if (totalLen == 0 || totalLen > (16 * 1024 * 1024)) {
        return;
    }

    CMTime pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer);
    uint32_t pts90k = 0;
    if (CMTIME_IS_VALID(pts) && !CMTIME_IS_INDEFINITE(pts)) {
        CMTime scaled = CMTimeConvertScale(pts, 90000, kCMTimeRoundingMethod_Default);
        pts90k = (uint32_t)((uint64_t)scaled.value & 0xffffffffULL);
    } else {
        pts90k = (uint32_t)((uint64_t)([[NSProcessInfo processInfo] systemUptime] * 90000.0) & 0xffffffffULL);
    }

    uint8_t header[16];
    uint32_t flags = ((uint32_t)(nalLenSize & 0xff) << 8) | (isKey ? 1u : 0u);
    putBE32(header + 0, pts90k);
    putBE32(header + 4, flags);
    putBE32(header + 8, (uint32_t)paramLen);
    putBE32(header + 12, (uint32_t)totalLen);

    pthread_mutex_lock(&sess->_writeLock);
    int fd = sess->_pipeFD;
    if (fd >= 0 && !atomic_load(&sess->_stopped)) {
        const uint8_t *avccPtr = NULL;
        size_t lenAtOffset = 0;
        char *rawPtr = NULL;
        if (CMBlockBufferGetDataPointer(block, 0, &lenAtOffset, NULL, &rawPtr) == noErr && rawPtr && lenAtOffset >= totalLen) {
            avccPtr = (const uint8_t *)rawPtr;
        } else {
            if (totalLen > sess->_copyCap) {
                uint8_t *nb = (uint8_t *)realloc(sess->_copyBuf, totalLen);
                if (nb) {
                    sess->_copyBuf = nb;
                    sess->_copyCap = totalLen;
                }
            }
            if (sess->_copyBuf && sess->_copyCap >= totalLen &&
                CMBlockBufferCopyDataBytes(block, 0, totalLen, sess->_copyBuf) == noErr) {
                avccPtr = sess->_copyBuf;
            }
        }
        if (avccPtr) {
            int err = sckWriteAll(fd, header, sizeof(header));
            if (err == 0 && paramLen > 0) {
                err = sckWriteAll(fd, paramBuf, paramLen);
            }
            if (err == 0) {
                err = sckWriteAll(fd, avccPtr, totalLen);
            }
            if (err != 0) {
                atomic_store(&sess->_stopped, 1);
            }
        }
    }
    pthread_mutex_unlock(&sess->_writeLock);
}

API_AVAILABLE(macos(12.3))
@implementation LinzhuoSCKSession

- (instancetype)init {
    self = [super init];
    if (self) {
        atomic_store(&_stopped, 0);
        pthread_mutex_init(&_writeLock, NULL);
        _pipeFD = -1;
        _vtSession = NULL;
        _lastPixelBuf = NULL;
        _frameCount = 0;
        _lastFrameMs = 0;
        _lastPTS90k = 0;
        _targetFPS = 60;
        _copyBuf = NULL;
        _copyCap = 0;
    }
    return self;
}

- (void)dealloc {
    if (_lastPixelBuf) {
        CVPixelBufferRelease(_lastPixelBuf);
        _lastPixelBuf = NULL;
    }
    if (_copyBuf) {
        free(_copyBuf);
        _copyBuf = NULL;
    }
    if (_interleaveBuf) {
        free(_interleaveBuf);
        _interleaveBuf = NULL;
    }
    pthread_mutex_destroy(&_writeLock);
}

- (void)stopAndClose {
    // The Go owner releases the native handle exactly once. A stream or pipe
    // error can already have stopped frame delivery before this cleanup runs.
    atomic_store(&_stopped, 1);
    if (_heartbeat) {
        dispatch_source_cancel(_heartbeat);
        _heartbeat = nil;
    }
    SCStream *s = _stream;
    _stream = nil;
    if (s) {
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        [s stopCaptureWithCompletionHandler:^(NSError * _Nullable error) {
            (void)error;
            dispatch_semaphore_signal(sem);
        }];
        dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(2 * NSEC_PER_SEC)));
    }
    // Wait for any in-flight sampleQueue encode work before invalidating VTCompressionSession.
    if (_sampleQueue) {
        dispatch_sync(_sampleQueue, ^{});
    }
    if (_vtSession) {
        VTCompressionSessionInvalidate(_vtSession);
        CFRelease(_vtSession);
        _vtSession = NULL;
    }
    pthread_mutex_lock(&_writeLock);
    if (_pipeFD >= 0) {
        close(_pipeFD);
        _pipeFD = -1;
    }
    pthread_mutex_unlock(&_writeLock);
    if (_lastPixelBuf) {
        CVPixelBufferRelease(_lastPixelBuf);
        _lastPixelBuf = NULL;
    }
}

- (void)stream:(SCStream *)stream didStopWithError:(NSError *)error {
    (void)stream;
    (void)error;
    if (!atomic_exchange(&_stopped, 1)) {
        pthread_mutex_lock(&_writeLock);
        if (_pipeFD >= 0) {
            close(_pipeFD);
            _pipeFD = -1;
        }
        pthread_mutex_unlock(&_writeLock);
    }
}

- (void)encodePixelBuffer:(CVPixelBufferRef)img forceKey:(BOOL)forceKey {
    if (!img || !_vtSession || atomic_load(&_stopped)) {
        return;
    }
    double uptime = [[NSProcessInfo processInfo] systemUptime];
    int64_t pts90k = (int64_t)(uptime * 90000.0);
    if (pts90k <= _lastPTS90k) {
        pts90k = _lastPTS90k + 1;
    }
    _lastPTS90k = pts90k;
    int fps = _targetFPS > 0 ? _targetFPS : 60;
    CMTime pts = CMTimeMake(pts90k, 90000);
    CMTime dur = CMTimeMake(90000 / fps, 90000);
    CFDictionaryRef props = NULL;
    if (forceKey) {
        NSDictionary *d = @{ (__bridge NSString *)kVTEncodeFrameOptionKey_ForceKeyFrame : @YES };
        props = (__bridge CFDictionaryRef)d;
        VTCompressionSessionEncodeFrame(_vtSession, img, pts, dur, props, NULL, NULL);
    } else {
        VTCompressionSessionEncodeFrame(_vtSession, img, pts, dur, NULL, NULL, NULL);
    }
    _frameCount++;
    _lastFrameMs = (uint64_t)(uptime * 1000.0);
}

- (void)stream:(SCStream *)stream didOutputSampleBuffer:(CMSampleBufferRef)sampleBuffer ofType:(SCStreamOutputType)type {
    (void)stream;
    if (atomic_load(&_stopped) || !CMSampleBufferIsValid(sampleBuffer) || !CMSampleBufferDataIsReady(sampleBuffer)) {
        return;
    }

    if (_audioOnly) {
        if (@available(macOS 13.0, *)) {
            if (type != SCStreamOutputTypeAudio) {
                return;
            }
            CMFormatDescriptionRef fmtDesc = CMSampleBufferGetFormatDescription(sampleBuffer);
            if (!fmtDesc) {
                return;
            }
            const AudioStreamBasicDescription *asbd = CMAudioFormatDescriptionGetStreamBasicDescription(fmtDesc);
            if (!asbd || asbd->mBitsPerChannel != 32 || (asbd->mFormatFlags & kAudioFormatFlagIsFloat) == 0) {
                return;
            }
            size_t ablSize = 0;
            OSStatus st = CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
                sampleBuffer, &ablSize, NULL, 0, NULL, NULL, 0, NULL);
            if (st != noErr || ablSize == 0) {
                return;
            }
            AudioBufferList *abl = (AudioBufferList *)malloc(ablSize);
            if (!abl) {
                return;
            }
            CMBlockBufferRef blockBuf = NULL;
            st = CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
                sampleBuffer, NULL, abl, ablSize, NULL, NULL,
                kCMSampleBufferFlag_AudioBufferList_Assure16ByteAlignment, &blockBuf);
            if (st == noErr && abl->mNumberBuffers > 0) {
                pthread_mutex_lock(&_writeLock);
                int fd = _pipeFD;
                if (fd >= 0 && !atomic_load(&_stopped)) {
                    int nonInterleaved = (asbd->mFormatFlags & kAudioFormatFlagIsNonInterleaved) != 0;
                    if (nonInterleaved && abl->mNumberBuffers >= 2) {
                        const float *left = (const float *)abl->mBuffers[0].mData;
                        const float *right = (const float *)abl->mBuffers[1].mData;
                        size_t frames = abl->mBuffers[0].mDataByteSize / sizeof(float);
                        size_t rightFrames = abl->mBuffers[1].mDataByteSize / sizeof(float);
                        if (rightFrames < frames) {
                            frames = rightFrames;
                        }
                        if (left && right && frames > 0) {
                            size_t need = frames * 2;
                            if (need > _interleaveCap) {
                                float *nb = (float *)realloc(_interleaveBuf, need * sizeof(float));
                                if (nb) {
                                    _interleaveBuf = nb;
                                    _interleaveCap = need;
                                }
                            }
                            if (_interleaveBuf && _interleaveCap >= need) {
                                for (size_t i = 0; i < frames; i++) {
                                    _interleaveBuf[i * 2] = left[i];
                                    _interleaveBuf[i * 2 + 1] = right[i];
                                }
                                if (sckWriteAll(fd, (const uint8_t *)_interleaveBuf, need * sizeof(float)) != 0) {
                                    atomic_store(&_stopped, 1);
                                }
                            }
                        }
                    } else if (abl->mBuffers[0].mData && abl->mBuffers[0].mDataByteSize > 0) {
                        if (asbd->mChannelsPerFrame == 1) {
                            const float *mono = (const float *)abl->mBuffers[0].mData;
                            size_t frames = abl->mBuffers[0].mDataByteSize / sizeof(float);
                            size_t need = frames * 2;
                            if (need > _interleaveCap) {
                                float *nb = (float *)realloc(_interleaveBuf, need * sizeof(float));
                                if (nb) {
                                    _interleaveBuf = nb;
                                    _interleaveCap = need;
                                }
                            }
                            if (_interleaveBuf && _interleaveCap >= need) {
                                for (size_t i = 0; i < frames; i++) {
                                    _interleaveBuf[i * 2] = mono[i];
                                    _interleaveBuf[i * 2 + 1] = mono[i];
                                }
                                if (sckWriteAll(fd, (const uint8_t *)_interleaveBuf, need * sizeof(float)) != 0) {
                                    atomic_store(&_stopped, 1);
                                }
                            }
                        } else {
                            if (sckWriteAll(fd, (const uint8_t *)abl->mBuffers[0].mData, abl->mBuffers[0].mDataByteSize) != 0) {
                                atomic_store(&_stopped, 1);
                            }
                        }
                    }
                }
                pthread_mutex_unlock(&_writeLock);
            }
            if (blockBuf) {
                CFRelease(blockBuf);
            }
            free(abl);
        }
        return;
    }

    if (type != SCStreamOutputTypeScreen) {
        return;
    }
    CFArrayRef attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, false);
    if (attachments && CFArrayGetCount(attachments) > 0) {
        NSDictionary *dict = (__bridge NSDictionary *)CFArrayGetValueAtIndex(attachments, 0);
        NSNumber *statusNum = dict[sckFrameInfoStatusKey()];
        if (statusNum) {
            NSInteger stVal = statusNum.integerValue;
            if (stVal == SCFrameStatusBlank || stVal == SCFrameStatusSuspended || stVal == SCFrameStatusStopped) {
                return;
            }
        }
    }
    CVImageBufferRef img = CMSampleBufferGetImageBuffer(sampleBuffer);
    if (!img) {
        return;
    }
    // Retain GPU IOSurface pixel buffer directly (zero CPU copy) for static-screen heartbeat.
    CVPixelBufferRef prev = _lastPixelBuf;
    _lastPixelBuf = CVPixelBufferRetain(img);
    if (prev) {
        CVPixelBufferRelease(prev);
    }
    BOOL forceKey = (_frameCount == 0);
    [self encodePixelBuffer:img forceKey:forceKey];
}

@end

static char* copyNSErrorMessage(NSError *err, const char *fallback) {
    if (err && err.localizedDescription) {
        const char *u = [err.localizedDescription UTF8String];
        if (u && *u) {
            return strdup(u);
        }
    }
    return strdup(fallback);
}

static uintptr_t linzhuoSCKStartVideo(
    int displayIdx, int maxW, int maxH, int fps, int bitrateKbps, int profileCode,
    int pipeFD, int *actualW, int *actualH, uintptr_t *failedHandle, char **errOut
) {
    *errOut = NULL;
    *failedHandle = 0;
    if (@available(macOS 12.3, *)) {
        if (!ensureSCKLoaded()) {
            *errOut = strdup("ScreenCaptureKit 不可用");
            return 0;
        }
        @autoreleasepool {
            __block SCShareableContent *content = nil;
            __block NSError *contentErr = nil;
            dispatch_semaphore_t sem = dispatch_semaphore_create(0);
            Class clsShareable = NSClassFromString(@"SCShareableContent");
            [(id)clsShareable getShareableContentExcludingDesktopWindows:NO
                                                     onScreenWindowsOnly:YES
                                                       completionHandler:^(SCShareableContent *c, NSError *e) {
                content = c;
                contentErr = e;
                dispatch_semaphore_signal(sem);
            }];
            if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC))) != 0) {
                *errOut = strdup("ScreenCaptureKit 获取屏幕列表超时");
                return 0;
            }
            if (contentErr || !content || content.displays.count == 0) {
                *errOut = copyNSErrorMessage(contentErr, "未检测到可用显示器或缺少屏幕录制权限");
                return 0;
            }

            SCDisplay *target = content.displays[0];
            if (displayIdx == 0) {
                CGDirectDisplayID mainID = CGMainDisplayID();
                for (SCDisplay *d in content.displays) {
                    if (d.displayID == mainID) {
                        target = d;
                        break;
                    }
                }
            } else if (displayIdx > 0 && (NSUInteger)displayIdx < content.displays.count) {
                target = content.displays[(NSUInteger)displayIdx];
            }

            // Compute Retina-aware output dimensions capped to maxW x maxH, width 16px-aligned.
            size_t srcW = (size_t)target.width;
            size_t srcH = (size_t)target.height;
            CGDisplayModeRef mode = CGDisplayCopyDisplayMode(target.displayID);
            if (mode) {
                size_t pw = CGDisplayModeGetPixelWidth(mode);
                size_t ph = CGDisplayModeGetPixelHeight(mode);
                CGDisplayModeRelease(mode);
                if (pw > 0 && ph > 0) {
                    srcW = pw;
                    srcH = ph;
                }
            }
            double scale = 1.0;
            if (maxW > 0 && (double)maxW / (double)srcW < scale) {
                scale = (double)maxW / (double)srcW;
            }
            if (maxH > 0 && (double)maxH / (double)srcH < scale) {
                scale = (double)maxH / (double)srcH;
            }
            size_t outW = (size_t)llround((double)srcW * scale);
            size_t outH = (size_t)llround((double)srcH * scale);
            size_t alignedW = (outW + 8) & ~(size_t)15;
            if (maxW > 0 && alignedW > (size_t)maxW) {
                alignedW = ((size_t)maxW) & ~(size_t)15;
            }
            outW = alignedW >= 16 ? alignedW : (outW & ~(size_t)1);
            outH = outH & ~(size_t)1;
            if (maxH > 0 && outH > (size_t)maxH) {
                outH = ((size_t)maxH) & ~(size_t)1;
            }
            if (outW < 16) outW = 16;
            if (outH < 16) outH = 16;
            if (fps <= 0) fps = 30;
            if (bitrateKbps < sckMinimumBitrateKbps) bitrateKbps = 2000;

            LinzhuoSCKSession *sess = [[LinzhuoSCKSession alloc] init];
            sess->_targetFPS = fps;
            sess.audioOnly = 0;

            NSDictionary *encSpec = @{
                (__bridge NSString *)kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder : @YES,
            };
            VTCompressionSessionRef vtSession = NULL;
            OSStatus vtSt = VTCompressionSessionCreate(
                kCFAllocatorDefault,
                (int32_t)outW,
                (int32_t)outH,
                kCMVideoCodecType_H264,
                (__bridge CFDictionaryRef)encSpec,
                NULL,
                NULL,
                linzhuoVTOutputCallback,
                (__bridge void *)sess,
                &vtSession
            );
            if (vtSt != noErr || !vtSession) {
                char msgBuf[128];
                snprintf(msgBuf, sizeof(msgBuf), "VideoToolbox 创建硬件编码器失败 (OSStatus=%d)", (int)vtSt);
                *errOut = strdup(msgBuf);
                return 0;
            }

            // Ultra-low-latency real-time H.264 configuration (0 B-frames, 0 frame delay, 2s GOP).
            VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_RealTime, kCFBooleanTrue);
            VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_AllowFrameReordering, kCFBooleanFalse);
            int32_t zeroDelay = 0;
            CFNumberRef delayNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &zeroDelay);
            if (delayNum) {
                VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_MaxFrameDelayCount, delayNum);
                CFRelease(delayNum);
            }
            CFStringRef prof = kVTProfileLevel_H264_Main_AutoLevel;
            if (profileCode == 0) {
                prof = kVTProfileLevel_H264_Baseline_AutoLevel;
            } else if (profileCode == 2) {
                prof = kVTProfileLevel_H264_High_AutoLevel;
            }
            VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_ProfileLevel, prof);

            int32_t gop = fps * 2;
            if (gop < 60) gop = 60;
            if (gop > 120) gop = 120;
            CFNumberRef gopNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &gop);
            if (gopNum) {
                VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_MaxKeyFrameInterval, gopNum);
                CFRelease(gopNum);
            }
            double gopDur = 2.0;
            CFNumberRef gopDurNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberDoubleType, &gopDur);
            if (gopDurNum) {
                VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration, gopDurNum);
                CFRelease(gopDurNum);
            }
            int32_t fps32 = fps;
            CFNumberRef fpsNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &fps32);
            if (fpsNum) {
                VTSessionSetProperty(vtSession, kVTCompressionPropertyKey_ExpectedFrameRate, fpsNum);
                CFRelease(fpsNum);
            }
            if (linzhuoVTSetAverageBitrate(vtSession, bitrateKbps) == noErr) {
                sess->_bitrateKbps = bitrateKbps;
            }
            linzhuoVTSetDataRateLimit(vtSession, bitrateKbps);

            vtSt = VTCompressionSessionPrepareToEncodeFrames(vtSession);
            if (vtSt != noErr) {
                VTCompressionSessionInvalidate(vtSession);
                CFRelease(vtSession);
                char msgBuf[128];
                snprintf(msgBuf, sizeof(msgBuf), "VideoToolbox 初始化编码会话失败 (OSStatus=%d)", (int)vtSt);
                *errOut = strdup(msgBuf);
                return 0;
            }
            sess->_vtSession = vtSession;

            Class clsFilter = NSClassFromString(@"SCContentFilter");
            Class clsCfg = NSClassFromString(@"SCStreamConfiguration");
            SCContentFilter *filter = [(SCContentFilter *)[clsFilter alloc] initWithDisplay:target excludingWindows:@[]];
            SCStreamConfiguration *cfg = [[clsCfg alloc] init];
            cfg.width = outW;
            cfg.height = outH;
            cfg.scalesToFit = YES;
            cfg.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange;
            cfg.minimumFrameInterval = CMTimeMake(1, fps);
            cfg.showsCursor = YES;
            cfg.queueDepth = 3;

            sess.sampleQueue = dispatch_queue_create("cn.zj-ai.linzhuo.sck.video", DISPATCH_QUEUE_SERIAL);

            Class clsStream = NSClassFromString(@"SCStream");
            SCStream *stream = [(SCStream *)[clsStream alloc] initWithFilter:filter configuration:cfg delegate:sess];
            NSError *addErr = nil;
            if (![stream addStreamOutput:sess type:SCStreamOutputTypeScreen sampleHandlerQueue:sess.sampleQueue error:&addErr]) {
                VTCompressionSessionInvalidate(vtSession);
                CFRelease(vtSession);
                sess->_vtSession = NULL;
                *errOut = copyNSErrorMessage(addErr, "无法添加 ScreenCaptureKit 视频输出");
                return 0;
            }
            sess.stream = stream;
            sess->_pipeFD = pipeFD;

            __block NSError *startErr = nil;
            dispatch_semaphore_t startSem = dispatch_semaphore_create(0);
            [stream startCaptureWithCompletionHandler:^(NSError * _Nullable e) {
                startErr = e;
                dispatch_semaphore_signal(startSem);
            }];
            if (dispatch_semaphore_wait(startSem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC))) != 0) {
                *errOut = strdup("ScreenCaptureKit 启动超时");
                // Capture callbacks may already be running. Hand the session
                // to Go so it can close the reader before stopping callbacks.
                *failedHandle = (uintptr_t)CFBridgingRetain(sess);
                return 0;
            }
            if (startErr) {
                *errOut = copyNSErrorMessage(startErr, "ScreenCaptureKit 启动失败（请确认已允许屏幕录制权限）");
                *failedHandle = (uintptr_t)CFBridgingRetain(sess);
                return 0;
            }

            // Re-encode the retained GPU pixel buffer every 400ms on completely static desktops
            // (zero CPU copy) so stallTimeout never triggers while static-screen bitrate stays minimal.
            dispatch_source_t timer = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, sess.sampleQueue);
            dispatch_source_set_timer(timer,
                dispatch_time(DISPATCH_TIME_NOW, (int64_t)(400 * NSEC_PER_MSEC)),
                (uint64_t)(400 * NSEC_PER_MSEC),
                (uint64_t)(50 * NSEC_PER_MSEC));
            __weak LinzhuoSCKSession *weakSess = sess;
            dispatch_source_set_event_handler(timer, ^{
                LinzhuoSCKSession *s = weakSess;
                if (!s || atomic_load(&s->_stopped) || !s->_lastPixelBuf) {
                    return;
                }
                uint64_t nowMs = (uint64_t)([[NSProcessInfo processInfo] systemUptime] * 1000.0);
                if (nowMs >= s->_lastFrameMs && nowMs - s->_lastFrameMs >= 350) {
                    [s encodePixelBuffer:s->_lastPixelBuf forceKey:NO];
                }
            });
            sess.heartbeat = timer;
            dispatch_resume(timer);

            *actualW = (int)outW;
            *actualH = (int)outH;
            return (uintptr_t)CFBridgingRetain(sess);
        }
    }
    *errOut = strdup("ScreenCaptureKit requires macOS 12.3+");
    return 0;
}

static uintptr_t linzhuoSCKStartAudio(int pipeFD, uintptr_t *failedHandle, char **errOut) {
    *errOut = NULL;
    *failedHandle = 0;
    if (@available(macOS 13.0, *)) {
        if (!ensureSCKLoaded()) {
            *errOut = strdup("ScreenCaptureKit 不可用");
            return 0;
        }
        @autoreleasepool {
            __block SCShareableContent *content = nil;
            __block NSError *contentErr = nil;
            dispatch_semaphore_t sem = dispatch_semaphore_create(0);
            Class clsShareable = NSClassFromString(@"SCShareableContent");
            [(id)clsShareable getShareableContentExcludingDesktopWindows:NO
                                                     onScreenWindowsOnly:YES
                                                       completionHandler:^(SCShareableContent *c, NSError *e) {
                content = c;
                contentErr = e;
                dispatch_semaphore_signal(sem);
            }];
            if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC))) != 0) {
                *errOut = strdup("ScreenCaptureKit 音频初始化超时");
                return 0;
            }
            if (contentErr || !content || content.displays.count == 0) {
                *errOut = copyNSErrorMessage(contentErr, "未检测到可用显示器或缺少屏幕录制权限");
                return 0;
            }
            SCDisplay *target = content.displays[0];
            CGDirectDisplayID mainID = CGMainDisplayID();
            for (SCDisplay *d in content.displays) {
                if (d.displayID == mainID) {
                    target = d;
                    break;
                }
            }
            Class clsFilter = NSClassFromString(@"SCContentFilter");
            Class clsCfg = NSClassFromString(@"SCStreamConfiguration");
            SCContentFilter *filter = [(SCContentFilter *)[clsFilter alloc] initWithDisplay:target excludingWindows:@[]];
            SCStreamConfiguration *cfg = [[clsCfg alloc] init];
            cfg.width = 2;
            cfg.height = 2;
            cfg.minimumFrameInterval = CMTimeMake(1, 1);
            cfg.showsCursor = NO;
            cfg.capturesAudio = YES;
            cfg.excludesCurrentProcessAudio = YES;
            cfg.sampleRate = 48000;
            cfg.channelCount = 2;

            LinzhuoSCKSession *sess = [[LinzhuoSCKSession alloc] init];
            sess.audioOnly = 1;
            sess.sampleQueue = dispatch_queue_create("cn.zj-ai.linzhuo.sck.audio", DISPATCH_QUEUE_SERIAL);

            Class clsStream = NSClassFromString(@"SCStream");
            SCStream *stream = [(SCStream *)[clsStream alloc] initWithFilter:filter configuration:cfg delegate:sess];
            NSError *addErr = nil;
            if (![stream addStreamOutput:sess type:SCStreamOutputTypeAudio sampleHandlerQueue:sess.sampleQueue error:&addErr]) {
                *errOut = copyNSErrorMessage(addErr, "无法添加 ScreenCaptureKit 系统声音输出");
                return 0;
            }
            sess.stream = stream;
            sess->_pipeFD = pipeFD;

            __block NSError *startErr = nil;
            dispatch_semaphore_t startSem = dispatch_semaphore_create(0);
            [stream startCaptureWithCompletionHandler:^(NSError * _Nullable e) {
                startErr = e;
                dispatch_semaphore_signal(startSem);
            }];
            if (dispatch_semaphore_wait(startSem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC))) != 0) {
                *errOut = strdup("ScreenCaptureKit 音频启动超时");
                *failedHandle = (uintptr_t)CFBridgingRetain(sess);
                return 0;
            }
            if (startErr) {
                *errOut = copyNSErrorMessage(startErr, "ScreenCaptureKit 音频启动失败（请确认已允许屏幕录制权限）");
                *failedHandle = (uintptr_t)CFBridgingRetain(sess);
                return 0;
            }
            return (uintptr_t)CFBridgingRetain(sess);
        }
    }
    *errOut = strdup("macOS 系统声音采集需要 macOS 13.0 或更高版本");
    return 0;
}

typedef struct {
    int active;
    OSStatus average;
    OSStatus limit;
    OSStatus rollback;
} LinzhuoSCKBitrateResult;

static LinzhuoSCKBitrateResult linzhuoSCKSetVideoBitrate(uintptr_t handle, int kbps) {
    __block LinzhuoSCKBitrateResult result = {0};
    if (kbps < sckMinimumBitrateKbps) {
        return result;
    }
    if (@available(macOS 12.3, *)) {
        LinzhuoSCKSession *sess = (__bridge LinzhuoSCKSession *)(void *)handle;
        dispatch_sync(sess.sampleQueue, ^{
            @autoreleasepool {
                if (atomic_load(&sess->_stopped) || !sess->_vtSession) {
                    return;
                }
                result.active = 1;
                result.average = linzhuoVTSetAverageBitrate(sess->_vtSession, kbps);
                if (result.average != noErr) {
                    return;
                }
                result.limit = linzhuoVTSetDataRateLimit(sess->_vtSession, kbps);
                if (result.limit != noErr) {
                    result.rollback = sess->_bitrateKbps > 0
                        ? linzhuoVTSetAverageBitrate(sess->_vtSession, sess->_bitrateKbps)
                        : kVTPropertyNotSupportedErr;
                    return;
                }
                sess->_bitrateKbps = kbps;
            }
        });
    }
    return result;
}

static void linzhuoSCKStop(uintptr_t handle) {
    if (handle == 0) {
        return;
    }
    if (@available(macOS 12.3, *)) {
        @autoreleasepool {
            LinzhuoSCKSession *sess = (__bridge_transfer LinzhuoSCKSession *)(void *)handle;
            [sess stopAndClose];
        }
    }
}
*/
import "C"

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func sckVideoSupported() bool {
	return C.linzhuoSCKVideoSupported() != 0
}

func sckAudioSupported() bool {
	return C.linzhuoSCKAudioSupported() != 0
}

type sckAudioStream struct {
	handle    uintptr
	reader    *os.File
	closeOnce sync.Once
}

func openSCKPipe() (*os.File, int, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, -1, err
	}
	fd, err := unix.FcntlInt(w.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	_ = w.Close()
	if err != nil {
		_ = r.Close()
		return nil, -1, err
	}
	// C callbacks use write(2) directly. Closing the Go reader must only
	// return EPIPE, even if a native callback is writing at the same time.
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETNOSIGPIPE, 1); err != nil {
		_ = unix.Close(fd)
		_ = r.Close()
		return nil, -1, fmt.Errorf("disable SIGPIPE on ScreenCaptureKit pipe: %w", err)
	}
	return r, fd, nil
}

func sckStartError(reader *os.File, fd int, handle uintptr, detail *C.char, fallback string) error {
	_ = reader.Close()
	if handle != 0 {
		C.linzhuoSCKStop(C.uintptr_t(handle))
	} else {
		_ = unix.Close(fd)
	}
	if detail != nil {
		defer C.free(unsafe.Pointer(detail))
		return errors.New(C.GoString(detail))
	}
	return errors.New(fallback)
}

func openSCKAudio() (*sckAudioStream, error) {
	r, fd, err := openSCKPipe()
	if err != nil {
		return nil, err
	}
	var cErr *C.char
	var failedHandle C.uintptr_t
	h := uintptr(C.linzhuoSCKStartAudio(C.int(fd), &failedHandle, &cErr))
	if h == 0 {
		return nil, sckStartError(r, fd, uintptr(failedHandle), cErr, "ScreenCaptureKit 音频启动失败")
	}
	return &sckAudioStream{handle: h, reader: r}, nil
}

func (s *sckAudioStream) Close() {
	// The cancellation callback and the caller's deferred cleanup can race.
	// The reader stays valid for an in-flight Read until Close wakes it up.
	s.closeOnce.Do(func() {
		_ = s.reader.Close()
		C.linzhuoSCKStop(C.uintptr_t(s.handle))
	})
}

// streamSCKVideo captures GPU-scaled frames via macOS ScreenCaptureKit and encodes
// them zero-copy in hardware VideoToolbox (VTCompressionSession), packetizing H.264
// NAL units directly to RFC 6184 RTP without CPU copies or an FFmpeg video subprocess.
func streamSCKVideo(ctx context.Context, config Config, encoder encoderSettings, write func([]byte) error) (bool, error) {
	if !sckVideoSupported() {
		return false, errors.New("ScreenCaptureKit unavailable")
	}
	r, fd, err := openSCKPipe()
	if err != nil {
		return false, err
	}

	profileCode := 1 // main
	switch strings.ToLower(config.H264Profile) {
	case "baseline", "constrained_baseline":
		profileCode = 0
	case "high":
		profileCode = 2
	}

	displayIdx, _ := strconv.Atoi(config.Display)
	startAt := time.Now()
	var actualW, actualH C.int
	var cErr *C.char
	var failedHandle C.uintptr_t
	handle := uintptr(C.linzhuoSCKStartVideo(
		C.int(displayIdx), C.int(config.Width), C.int(config.Height), C.int(config.FPS),
		C.int(config.BitrateKbps), C.int(profileCode),
		C.int(fd), &actualW, &actualH, &failedHandle, &cErr,
	))
	if handle == 0 {
		return false, sckStartError(r, fd, uintptr(failedHandle), cErr, "ScreenCaptureKit+VideoToolbox 视频启动失败")
	}

	stopUpdates := config.BitrateUpdates.bind(ctx, func(kbps int) error {
		result := C.linzhuoSCKSetVideoBitrate(C.uintptr_t(handle), C.int(kbps))
		if result.active == 0 {
			return ErrLiveBitrateUnsupported
		}
		if result.average != 0 {
			return fmt.Errorf("VideoToolbox bitrate update rejected: AverageBitRate OSStatus=%d", result.average)
		}
		if result.limit != 0 {
			return fmt.Errorf("VideoToolbox bitrate update rejected: DataRateLimits OSStatus=%d, AverageBitRate rollback OSStatus=%d", result.limit, result.rollback)
		}
		return nil
	})
	var stopOnce sync.Once
	stopNative := func() {
		stopOnce.Do(func() {
			// Release any pending native pipe write before joining the update
			// worker or stopping the sample queue it uses.
			_ = r.Close()
			stopUpdates()
			C.linzhuoSCKStop(C.uintptr_t(handle))
		})
	}
	defer stopNative()

	doneWatch := make(chan struct{})
	defer close(doneWatch)
	go func() {
		select {
		case <-ctx.Done():
			stopNative()
		case <-doneWatch:
		}
	}()

	slog.Info("starting ScreenCaptureKit + VideoToolbox zero-copy capture",
		"encoder", encoder.name, "size", fmt.Sprintf("%dx%d", int(actualW), int(actualH)),
		"fps", config.FPS, "bitrateKbps", config.BitrateKbps, "profile", config.H264Profile)

	const sckStartupTimeout = 3 * time.Second
	_ = r.SetReadDeadline(time.Now().Add(sckStartupTimeout))

	br := bufio.NewReaderSize(r, 256*1024)
	packetizer := newH264RTPPacketizer()
	var hdr [16]byte
	var payloadBuf []byte
	var nals [][]byte
	started := false

	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			if ctx.Err() != nil {
				return started, ctx.Err()
			}
			return started, fmt.Errorf("ScreenCaptureKit+VideoToolbox (%s): %w", encoder.name, err)
		}
		pts90k := binary.BigEndian.Uint32(hdr[0:4])
		flags := binary.BigEndian.Uint32(hdr[4:8])
		paramLen := int(binary.BigEndian.Uint32(hdr[8:12]))
		avccLen := int(binary.BigEndian.Uint32(hdr[12:16]))
		nalLenSize := int((flags >> 8) & 0xff)
		if nalLenSize < 1 || nalLenSize > 4 {
			nalLenSize = 4
		}
		need := paramLen + avccLen
		if paramLen < 0 || avccLen <= 0 || need > 16*1024*1024 {
			return started, fmt.Errorf("ScreenCaptureKit+VideoToolbox: invalid frame sizes param=%d avcc=%d", paramLen, avccLen)
		}
		if cap(payloadBuf) < need {
			payloadBuf = make([]byte, need)
		}
		buf := payloadBuf[:need]
		if _, err := io.ReadFull(br, buf); err != nil {
			if ctx.Err() != nil {
				return started, ctx.Err()
			}
			return started, fmt.Errorf("ScreenCaptureKit+VideoToolbox (%s) payload: %w", encoder.name, err)
		}

		nals = nals[:0]
		if paramLen > 0 {
			nals = append(nals, parseParamSets(buf[:paramLen])...)
		}
		nals = append(nals, parseAVCCNALUs(buf[paramLen:], nalLenSize)...)
		if len(nals) == 0 {
			continue
		}

		if !started {
			started = true
			slog.Info("ScreenCaptureKit+VideoToolbox zero-copy capture started",
				"size", fmt.Sprintf("%dx%d", int(actualW), int(actualH)),
				"fps", config.FPS, "firstFrameMs", time.Since(startAt).Milliseconds())
		}
		_ = r.SetReadDeadline(time.Now().Add(stallTimeout))

		if err := packetizer.Packetize(nals, pts90k, write); err != nil {
			return started, fmt.Errorf("deliver RTP packet: %w", err)
		}
	}
}
