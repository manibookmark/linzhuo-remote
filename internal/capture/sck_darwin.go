//go:build darwin && cgo

package capture

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework CoreMedia -framework CoreVideo -framework CoreGraphics -framework CoreAudio -framework Foundation

#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <CoreGraphics/CoreGraphics.h>
#import <CoreAudio/CoreAudio.h>
#import <Foundation/Foundation.h>
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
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
        return -1;
    }
    return 0;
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

API_AVAILABLE(macos(12.3))
@interface LinzhuoSCKSession : NSObject <SCStreamOutput, SCStreamDelegate>
@property (nonatomic, strong) SCStream *stream;
@property (nonatomic, strong) dispatch_queue_t sampleQueue;
@property (nonatomic, strong) dispatch_source_t heartbeat;
@property (nonatomic, assign) int pipeFD;
@property (nonatomic, assign) int audioOnly;
@property (nonatomic, assign) size_t outWidth;
@property (nonatomic, assign) size_t outHeight;
@property (nonatomic, assign) size_t frameBytes;
@property (nonatomic, assign) uint8_t *frameBuf;
@property (nonatomic, assign) uint8_t *lastFrame;
@property (nonatomic, assign) int hasLastFrame;
@property (nonatomic, assign) uint64_t lastFrameMs;
@property (nonatomic, assign) float *interleaveBuf;
@property (nonatomic, assign) size_t interleaveCap;
@property (nonatomic, assign) int stopped;
- (void)stopAndClose;
@end

API_AVAILABLE(macos(12.3))
@implementation LinzhuoSCKSession

- (void)dealloc {
    if (_frameBuf) {
        free(_frameBuf);
        _frameBuf = NULL;
    }
    if (_lastFrame) {
        free(_lastFrame);
        _lastFrame = NULL;
    }
    if (_interleaveBuf) {
        free(_interleaveBuf);
        _interleaveBuf = NULL;
    }
}

- (void)stopAndClose {
    if (_stopped) {
        return;
    }
    _stopped = 1;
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
    if (_pipeFD >= 0) {
        close(_pipeFD);
        _pipeFD = -1;
    }
}

- (void)stream:(SCStream *)stream didStopWithError:(NSError *)error {
    (void)stream;
    (void)error;
    if (!_stopped && _pipeFD >= 0) {
        _stopped = 1;
        if (_heartbeat) {
            dispatch_source_cancel(_heartbeat);
            _heartbeat = nil;
        }
        close(_pipeFD);
        _pipeFD = -1;
    }
}

- (void)stream:(SCStream *)stream didOutputSampleBuffer:(CMSampleBufferRef)sampleBuffer ofType:(SCStreamOutputType)type {
    (void)stream;
    if (_stopped || _pipeFD < 0 || !CMSampleBufferIsValid(sampleBuffer) || !CMSampleBufferDataIsReady(sampleBuffer)) {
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
                            if (sckWriteAll(_pipeFD, (const uint8_t *)_interleaveBuf, need * sizeof(float)) != 0) {
                                _stopped = 1;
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
                            if (sckWriteAll(_pipeFD, (const uint8_t *)_interleaveBuf, need * sizeof(float)) != 0) {
                                _stopped = 1;
                            }
                        }
                    } else {
                        if (sckWriteAll(_pipeFD, (const uint8_t *)abl->mBuffers[0].mData, abl->mBuffers[0].mDataByteSize) != 0) {
                            _stopped = 1;
                        }
                    }
                }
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
    if (!attachments || CFArrayGetCount(attachments) == 0) {
        return;
    }
    NSDictionary *dict = (__bridge NSDictionary *)CFArrayGetValueAtIndex(attachments, 0);
    NSNumber *statusNum = dict[sckFrameInfoStatusKey()];
    if (!statusNum || statusNum.integerValue != SCFrameStatusComplete) {
        return;
    }
    CVImageBufferRef img = CMSampleBufferGetImageBuffer(sampleBuffer);
    if (!img || CVPixelBufferGetPlaneCount(img) < 2) {
        return;
    }
    CVPixelBufferLockBaseAddress(img, kCVPixelBufferLock_ReadOnly);
    size_t yW = CVPixelBufferGetWidthOfPlane(img, 0);
    size_t yH = CVPixelBufferGetHeightOfPlane(img, 0);
    size_t yStride = CVPixelBufferGetBytesPerRowOfPlane(img, 0);
    const uint8_t *yBase = (const uint8_t *)CVPixelBufferGetBaseAddressOfPlane(img, 0);

    size_t uvH = CVPixelBufferGetHeightOfPlane(img, 1);
    size_t uvStride = CVPixelBufferGetBytesPerRowOfPlane(img, 1);
    const uint8_t *uvBase = (const uint8_t *)CVPixelBufferGetBaseAddressOfPlane(img, 1);

    int copied = 0;
    if (yBase && uvBase && yW == _outWidth && yH == _outHeight && uvH == _outHeight / 2 && yStride >= _outWidth && uvStride >= _outWidth) {
        uint8_t *dst = _frameBuf;
        for (size_t row = 0; row < _outHeight; row++) {
            memcpy(dst + row * _outWidth, yBase + row * yStride, _outWidth);
        }
        uint8_t *uvDst = dst + _outWidth * _outHeight;
        for (size_t row = 0; row < uvH; row++) {
            memcpy(uvDst + row * _outWidth, uvBase + row * uvStride, _outWidth);
        }
        copied = 1;
    }
    CVPixelBufferUnlockBaseAddress(img, kCVPixelBufferLock_ReadOnly);

    if (!copied) {
        return;
    }
    if (sckWriteAll(_pipeFD, _frameBuf, _frameBytes) != 0) {
        _stopped = 1;
        return;
    }
    memcpy(_lastFrame, _frameBuf, _frameBytes);
    _hasLastFrame = 1;
    _lastFrameMs = (uint64_t)([[NSProcessInfo processInfo] systemUptime] * 1000.0);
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

static uintptr_t linzhuoSCKStartVideo(int displayIdx, int maxW, int maxH, int fps, int pipeFD, int *actualW, int *actualH, char **errOut) {
    *errOut = NULL;
    if (@available(macOS 12.3, *)) {
        if (!ensureSCKLoaded()) {
            *errOut = strdup("ScreenCaptureKit 不可用");
            return 0;
        }
        @autoreleasepool {
            fcntl(pipeFD, F_SETNOSIGPIPE, 1);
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

            // Compute native pixel dimensions (Retina-aware) capped to maxW x maxH, even-aligned.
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
            size_t outW = ((size_t)((double)srcW * scale)) & ~(size_t)1;
            size_t outH = ((size_t)((double)srcH * scale)) & ~(size_t)1;
            if (outW < 2) outW = 2;
            if (outH < 2) outH = 2;

            Class clsFilter = NSClassFromString(@"SCContentFilter");
            Class clsCfg = NSClassFromString(@"SCStreamConfiguration");
            SCContentFilter *filter = [(SCContentFilter *)[clsFilter alloc] initWithDisplay:target excludingWindows:@[]];
            SCStreamConfiguration *cfg = [[clsCfg alloc] init];
            cfg.width = outW;
            cfg.height = outH;
            cfg.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange;
            cfg.minimumFrameInterval = CMTimeMake(1, fps > 0 ? fps : 30);
            cfg.showsCursor = YES;
            cfg.queueDepth = 3;

            LinzhuoSCKSession *sess = [[LinzhuoSCKSession alloc] init];
            sess.pipeFD = pipeFD;
            sess.audioOnly = 0;
            sess.outWidth = outW;
            sess.outHeight = outH;
            sess.frameBytes = outW * outH * 3 / 2;
            sess.frameBuf = (uint8_t *)malloc(sess.frameBytes);
            sess.lastFrame = (uint8_t *)malloc(sess.frameBytes);
            if (!sess.frameBuf || !sess.lastFrame) {
                *errOut = strdup("无法分配 ScreenCaptureKit 帧缓冲");
                return 0;
            }
            sess.sampleQueue = dispatch_queue_create("cn.zj-ai.linzhuo.sck.video", DISPATCH_QUEUE_SERIAL);

            Class clsStream = NSClassFromString(@"SCStream");
            SCStream *stream = [(SCStream *)[clsStream alloc] initWithFilter:filter configuration:cfg delegate:sess];
            NSError *addErr = nil;
            if (![stream addStreamOutput:sess type:SCStreamOutputTypeScreen sampleHandlerQueue:sess.sampleQueue error:&addErr]) {
                *errOut = copyNSErrorMessage(addErr, "无法添加 ScreenCaptureKit 视频输出");
                return 0;
            }
            sess.stream = stream;

            __block NSError *startErr = nil;
            dispatch_semaphore_t startSem = dispatch_semaphore_create(0);
            [stream startCaptureWithCompletionHandler:^(NSError * _Nullable e) {
                startErr = e;
                dispatch_semaphore_signal(startSem);
            }];
            if (dispatch_semaphore_wait(startSem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC))) != 0) {
                *errOut = strdup("ScreenCaptureKit 启动超时");
                return 0;
            }
            if (startErr) {
                *errOut = copyNSErrorMessage(startErr, "ScreenCaptureKit 启动失败（请确认已允许屏幕录制权限）");
                return 0;
            }

            // Re-emit latest frame every 400ms on completely static desktops so FFmpeg
            // never hits stallTimeout while keeping static-screen CPU/bitrate minimal.
            dispatch_source_t timer = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, sess.sampleQueue);
            dispatch_source_set_timer(timer,
                dispatch_time(DISPATCH_TIME_NOW, (int64_t)(400 * NSEC_PER_MSEC)),
                (uint64_t)(400 * NSEC_PER_MSEC),
                (uint64_t)(50 * NSEC_PER_MSEC));
            __weak LinzhuoSCKSession *weakSess = sess;
            dispatch_source_set_event_handler(timer, ^{
                LinzhuoSCKSession *s = weakSess;
                if (!s || s.stopped || s.pipeFD < 0 || !s.hasLastFrame) {
                    return;
                }
                uint64_t nowMs = (uint64_t)([[NSProcessInfo processInfo] systemUptime] * 1000.0);
                if (nowMs >= s.lastFrameMs && nowMs - s.lastFrameMs >= 350) {
                    if (sckWriteAll(s.pipeFD, s.lastFrame, s.frameBytes) != 0) {
                        s.stopped = 1;
                    } else {
                        s.lastFrameMs = nowMs;
                    }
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

static uintptr_t linzhuoSCKStartAudio(int pipeFD, char **errOut) {
    *errOut = NULL;
    if (@available(macOS 13.0, *)) {
        if (!ensureSCKLoaded()) {
            *errOut = strdup("ScreenCaptureKit 不可用");
            return 0;
        }
        @autoreleasepool {
            fcntl(pipeFD, F_SETNOSIGPIPE, 1);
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
            sess.pipeFD = pipeFD;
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

            __block NSError *startErr = nil;
            dispatch_semaphore_t startSem = dispatch_semaphore_create(0);
            [stream startCaptureWithCompletionHandler:^(NSError * _Nullable e) {
                startErr = e;
                dispatch_semaphore_signal(startSem);
            }];
            if (dispatch_semaphore_wait(startSem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC))) != 0) {
                *errOut = strdup("ScreenCaptureKit 音频启动超时");
                return 0;
            }
            if (startErr) {
                *errOut = copyNSErrorMessage(startErr, "ScreenCaptureKit 音频启动失败（请确认已允许屏幕录制权限）");
                return 0;
            }
            return (uintptr_t)CFBridgingRetain(sess);
        }
    }
    *errOut = strdup("macOS 系统声音采集需要 macOS 13.0 或更高版本");
    return 0;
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
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

func sckVideoSupported() bool {
	return C.linzhuoSCKVideoSupported() != 0
}

func sckAudioSupported() bool {
	return C.linzhuoSCKAudioSupported() != 0
}

type sckAudioStream struct {
	handle uintptr
	reader *os.File
}

func openSCKAudio() (*sckAudioStream, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	dupFD, err := syscall.Dup(int(w.Fd()))
	_ = w.Close()
	if err != nil {
		_ = r.Close()
		return nil, err
	}
	var cErr *C.char
	h := uintptr(C.linzhuoSCKStartAudio(C.int(dupFD), &cErr))
	if h == 0 {
		_ = syscall.Close(dupFD)
		_ = r.Close()
		msg := "ScreenCaptureKit 音频启动失败"
		if cErr != nil {
			msg = C.GoString(cErr)
			C.free(unsafe.Pointer(cErr))
		}
		return nil, errors.New(msg)
	}
	return &sckAudioStream{handle: h, reader: r}, nil
}

func (s *sckAudioStream) Close() {
	if s.handle != 0 {
		C.linzhuoSCKStop(C.uintptr_t(s.handle))
		s.handle = 0
	}
	if s.reader != nil {
		_ = s.reader.Close()
		s.reader = nil
	}
}

// streamSCKVideo captures GPU-scaled NV12 frames via macOS ScreenCaptureKit
// and pipes them into FFmpeg (h264_videotoolbox or libx264) for RTP output.
func streamSCKVideo(ctx context.Context, config Config, encoder encoderSettings, write func([]byte) error) (bool, error) {
	if !sckVideoSupported() {
		return false, errors.New("ScreenCaptureKit unavailable")
	}
	r, w, err := os.Pipe()
	if err != nil {
		return false, err
	}
	dupFD, err := syscall.Dup(int(w.Fd()))
	_ = w.Close()
	if err != nil {
		_ = r.Close()
		return false, err
	}
	displayIdx, _ := strconv.Atoi(config.Display)
	var actualW, actualH C.int
	var cErr *C.char
	handle := uintptr(C.linzhuoSCKStartVideo(
		C.int(displayIdx), C.int(config.Width), C.int(config.Height), C.int(config.FPS),
		C.int(dupFD), &actualW, &actualH, &cErr,
	))
	if handle == 0 {
		_ = syscall.Close(dupFD)
		_ = r.Close()
		msg := "ScreenCaptureKit 视频启动失败"
		if cErr != nil {
			msg = C.GoString(cErr)
			C.free(unsafe.Pointer(cErr))
		}
		return false, errors.New(msg)
	}
	defer func() {
		C.linzhuoSCKStop(C.uintptr_t(handle))
		_ = r.Close()
	}()

	listener := net.ListenConfig{Control: configureLoopbackSocket}
	conn, err := listener.ListenPacket(ctx, "udp4", "127.0.0.1:0")
	if err != nil {
		return false, fmt.Errorf("listen for FFmpeg RTP: %w", err)
	}
	defer conn.Close()
	_ = conn.(*net.UDPConn).SetReadBuffer(4 * 1024 * 1024)
	if err := conn.SetReadDeadline(time.Now().Add(startupTimeout)); err != nil {
		return false, err
	}

	args := ffmpegRawVideoArgs(config, encoder, int(actualW), int(actualH), conn.LocalAddr().String())
	slog.Info("starting ScreenCaptureKit + FFmpeg capture",
		"encoder", encoder.name, "size", fmt.Sprintf("%dx%d", int(actualW), int(actualH)),
		"fps", config.FPS, "args", strings.Join(args, " "))

	processCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stderr diagnosticTail
	cmd := ffmpegCommand(processCtx, config.FFmpeg, args...)
	cmd.Stdin = r
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("start FFmpeg (%s): %w", encoder.name, err)
	}
	_ = r.Close() // Child owns read end now.

	finished := make(chan error, 1)
	go func() {
		finished <- cmd.Wait()
		_ = conn.Close()
	}()

	var readErr, writeErr error
	started := false
	packet := make([]byte, packetSize+1)
	for {
		size, _, err := conn.ReadFrom(packet)
		if err != nil {
			readErr = err
			break
		}
		if size < 12 || size > packetSize || packet[0]>>6 != 2 || packet[1]&0x7f != payloadType {
			continue
		}
		if !started {
			started = true
			slog.Info("ScreenCaptureKit desktop capture started", "encoder", encoder.name, "size", fmt.Sprintf("%dx%d", int(actualW), int(actualH)))
		}
		if err := conn.SetReadDeadline(time.Now().Add(stallTimeout)); err != nil {
			readErr = err
			break
		}
		if err := write(packet[:size]); err != nil {
			writeErr = err
			break
		}
	}
	cancel()
	C.linzhuoSCKStop(C.uintptr_t(handle))
	handle = 0
	processErr := <-finished
	if ctx.Err() != nil {
		return started, ctx.Err()
	}
	if writeErr != nil {
		return started, fmt.Errorf("deliver RTP packet: %w", writeErr)
	}
	if errors.Is(readErr, net.ErrClosed) {
		readErr = processErr
		if readErr == nil {
			readErr = errors.New("FFmpeg exited")
		}
	}
	diagnostics := strings.TrimSpace(string(stderr))
	if diagnostics != "" {
		return started, fmt.Errorf("ScreenCaptureKit+FFmpeg (%s): %w\n%s", encoder.name, readErr, diagnostics)
	}
	return started, fmt.Errorf("ScreenCaptureKit+FFmpeg (%s): %w", encoder.name, readErr)
}
