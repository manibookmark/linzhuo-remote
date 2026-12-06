//go:build darwin && cgo

package capture

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework CoreAudio -framework AudioToolbox -framework CoreFoundation

#import <CoreAudio/CoreAudio.h>
#import <AudioToolbox/AudioToolbox.h>
#import <CoreFoundation/CoreFoundation.h>
#include <pthread.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

typedef struct {
    uint32_t id;
    char *uid;
    char *name;
    int inputChannels;
    int outputChannels;
    double sampleRate;
} LinzhuoCADevice;

static char* cfStringToCString(CFStringRef str) {
    if (!str) {
        return strdup("");
    }
    CFIndex len = CFStringGetLength(str);
    CFIndex maxSize = CFStringGetMaximumSizeForEncoding(len, kCFStringEncodingUTF8) + 1;
    char *buf = (char *)malloc((size_t)maxSize);
    if (!buf) {
        return strdup("");
    }
    if (!CFStringGetCString(str, buf, maxSize, kCFStringEncodingUTF8)) {
        free(buf);
        return strdup("");
    }
    return buf;
}

static int deviceChannelCount(AudioDeviceID devID, AudioObjectPropertyScope scope) {
    AudioObjectPropertyAddress addr = {
        kAudioDevicePropertyStreamConfiguration,
        scope,
        0
    };
    UInt32 size = 0;
    if (AudioObjectGetPropertyDataSize(devID, &addr, 0, NULL, &size) != noErr || size == 0) {
        return 0;
    }
    AudioBufferList *abl = (AudioBufferList *)malloc(size);
    if (!abl) {
        return 0;
    }
    int total = 0;
    if (AudioObjectGetPropertyData(devID, &addr, 0, NULL, &size, abl) == noErr) {
        for (UInt32 i = 0; i < abl->mNumberBuffers; i++) {
            total += (int)abl->mBuffers[i].mNumberChannels;
        }
    }
    free(abl);
    return total;
}

static int linzhuoCAListDevices(LinzhuoCADevice **outList, int *outCount) {
    *outList = NULL;
    *outCount = 0;
    AudioObjectPropertyAddress addr = {
        kAudioHardwarePropertyDevices,
        kAudioObjectPropertyScopeGlobal,
        0
    };
    UInt32 size = 0;
    if (AudioObjectGetPropertyDataSize(kAudioObjectSystemObject, &addr, 0, NULL, &size) != noErr || size == 0) {
        return 0;
    }
    int count = (int)(size / sizeof(AudioDeviceID));
    AudioDeviceID *ids = (AudioDeviceID *)malloc(size);
    if (!ids) {
        return -1;
    }
    if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &addr, 0, NULL, &size, ids) != noErr) {
        free(ids);
        return -1;
    }
    LinzhuoCADevice *list = (LinzhuoCADevice *)calloc((size_t)count, sizeof(LinzhuoCADevice));
    if (!list) {
        free(ids);
        return -1;
    }
    for (int i = 0; i < count; i++) {
        AudioDeviceID dev = ids[i];
        list[i].id = (uint32_t)dev;

        CFStringRef nameRef = NULL;
        UInt32 propSize = sizeof(nameRef);
        AudioObjectPropertyAddress nameAddr = { kAudioObjectPropertyName, kAudioObjectPropertyScopeGlobal, 0 };
        if (AudioObjectGetPropertyData(dev, &nameAddr, 0, NULL, &propSize, &nameRef) == noErr && nameRef) {
            list[i].name = cfStringToCString(nameRef);
            CFRelease(nameRef);
        } else {
            list[i].name = strdup("");
        }

        CFStringRef uidRef = NULL;
        propSize = sizeof(uidRef);
        AudioObjectPropertyAddress uidAddr = { kAudioDevicePropertyDeviceUID, kAudioObjectPropertyScopeGlobal, 0 };
        if (AudioObjectGetPropertyData(dev, &uidAddr, 0, NULL, &propSize, &uidRef) == noErr && uidRef) {
            list[i].uid = cfStringToCString(uidRef);
            CFRelease(uidRef);
        } else {
            list[i].uid = strdup("");
        }

        list[i].inputChannels = deviceChannelCount(dev, kAudioObjectPropertyScopeInput);
        list[i].outputChannels = deviceChannelCount(dev, kAudioObjectPropertyScopeOutput);

        Float64 rate = 48000.0;
        propSize = sizeof(rate);
        AudioObjectPropertyAddress rateAddr = { kAudioDevicePropertyNominalSampleRate, kAudioObjectPropertyScopeGlobal, 0 };
        if (AudioObjectGetPropertyData(dev, &rateAddr, 0, NULL, &propSize, &rate) == noErr && rate >= 8000.0 && rate <= 384000.0) {
            list[i].sampleRate = (double)rate;
        } else {
            list[i].sampleRate = 48000.0;
        }
    }
    free(ids);
    *outList = list;
    *outCount = count;
    return 0;
}

static void linzhuoCAFreeDevices(LinzhuoCADevice *list, int count) {
    if (!list) {
        return;
    }
    for (int i = 0; i < count; i++) {
        free(list[i].uid);
        free(list[i].name);
    }
    free(list);
}

static uint32_t linzhuoCAGetDefaultDevice(int isInput) {
    AudioObjectPropertyAddress addr = {
        isInput ? kAudioHardwarePropertyDefaultInputDevice : kAudioHardwarePropertyDefaultOutputDevice,
        kAudioObjectPropertyScopeGlobal,
        0
    };
    AudioDeviceID devID = kAudioObjectUnknown;
    UInt32 size = sizeof(devID);
    if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &addr, 0, NULL, &size, &devID) != noErr) {
        return 0;
    }
    return (uint32_t)devID;
}

static int linzhuoCASetDefaultDevice(int isInput, uint32_t id) {
    AudioObjectPropertyAddress addr = {
        isInput ? kAudioHardwarePropertyDefaultInputDevice : kAudioHardwarePropertyDefaultOutputDevice,
        kAudioObjectPropertyScopeGlobal,
        0
    };
    AudioDeviceID devID = (AudioDeviceID)id;
    return AudioObjectSetPropertyData(kAudioObjectSystemObject, &addr, 0, NULL, sizeof(devID), &devID) == noErr ? 0 : -1;
}

// Reads output mute state. Returns 1 if muted, 0 if unmuted, -1 if mute property unavailable.
static int linzhuoCAGetOutputMute(uint32_t id) {
    AudioDeviceID devID = (AudioDeviceID)id;
    UInt32 elements[3] = { 0, 1, 2 };
    for (int i = 0; i < 3; i++) {
        AudioObjectPropertyAddress addr = { kAudioDevicePropertyMute, kAudioObjectPropertyScopeOutput, elements[i] };
        if (!AudioObjectHasProperty(devID, &addr)) {
            continue;
        }
        UInt32 muted = 0;
        UInt32 size = sizeof(muted);
        if (AudioObjectGetPropertyData(devID, &addr, 0, NULL, &size, &muted) == noErr) {
            return muted ? 1 : 0;
        }
    }
    return -1;
}

static int linzhuoCASetOutputMute(uint32_t id, int mute) {
    AudioDeviceID devID = (AudioDeviceID)id;
    UInt32 val = mute ? 1 : 0;
    int changed = 0;
    AudioObjectPropertyAddress mainAddr = { kAudioDevicePropertyMute, kAudioObjectPropertyScopeOutput, 0 };
    if (AudioObjectHasProperty(devID, &mainAddr)) {
        Boolean settable = false;
        if (AudioObjectIsPropertySettable(devID, &mainAddr, &settable) == noErr && settable) {
            if (AudioObjectSetPropertyData(devID, &mainAddr, 0, NULL, sizeof(val), &val) == noErr) {
                return 0;
            }
        }
    }
    for (UInt32 ch = 1; ch <= 2; ch++) {
        AudioObjectPropertyAddress chAddr = { kAudioDevicePropertyMute, kAudioObjectPropertyScopeOutput, ch };
        if (!AudioObjectHasProperty(devID, &chAddr)) {
            continue;
        }
        Boolean settable = false;
        if (AudioObjectIsPropertySettable(devID, &chAddr, &settable) == noErr && settable) {
            if (AudioObjectSetPropertyData(devID, &chAddr, 0, NULL, sizeof(val), &val) == noErr) {
                changed = 1;
            }
        }
    }
    return changed ? 0 : -1;
}

static float linzhuoCAGetOutputVolume(uint32_t id) {
    AudioDeviceID devID = (AudioDeviceID)id;
    AudioObjectPropertyAddress addr = { kAudioHardwareServiceDeviceProperty_VirtualMainVolume, kAudioObjectPropertyScopeOutput, 0 };
    if (!AudioObjectHasProperty(devID, &addr)) {
        return -1.0f;
    }
    Float32 vol = -1.0f;
    UInt32 size = sizeof(vol);
    if (AudioObjectGetPropertyData(devID, &addr, 0, NULL, &size, &vol) != noErr) {
        return -1.0f;
    }
    return (float)vol;
}

static int linzhuoCASetOutputVolume(uint32_t id, float vol) {
    AudioDeviceID devID = (AudioDeviceID)id;
    AudioObjectPropertyAddress addr = { kAudioHardwareServiceDeviceProperty_VirtualMainVolume, kAudioObjectPropertyScopeOutput, 0 };
    if (!AudioObjectHasProperty(devID, &addr)) {
        return -1;
    }
    Float32 v = (Float32)vol;
    return AudioObjectSetPropertyData(devID, &addr, 0, NULL, sizeof(v), &v) == noErr ? 0 : -1;
}

typedef struct {
    AudioUnit unit;
    pthread_mutex_t mu;
    uint8_t *ring;
    size_t cap;
    size_t readPos;
    size_t writePos;
    size_t count;
    int running;
} LinzhuoCARender;

static OSStatus linzhuoCARenderCallback(
    void *inRefCon,
    AudioUnitRenderActionFlags *ioActionFlags,
    const AudioTimeStamp *inTimeStamp,
    UInt32 inBusNumber,
    UInt32 inNumberFrames,
    AudioBufferList *ioData
) {
    (void)ioActionFlags;
    (void)inTimeStamp;
    (void)inBusNumber;
    (void)inNumberFrames;
    LinzhuoCARender *ctx = (LinzhuoCARender *)inRefCon;
    if (!ctx || !ioData || ioData->mNumberBuffers == 0) {
        return noErr;
    }
    uint8_t *dst = (uint8_t *)ioData->mBuffers[0].mData;
    size_t need = (size_t)ioData->mBuffers[0].mDataByteSize;
    if (!dst || need == 0) {
        return noErr;
    }
    pthread_mutex_lock(&ctx->mu);
    size_t avail = ctx->count < need ? ctx->count : need;
    if (avail > 0) {
        size_t first = ctx->cap - ctx->readPos;
        if (first > avail) {
            first = avail;
        }
        memcpy(dst, ctx->ring + ctx->readPos, first);
        if (avail > first) {
            memcpy(dst + first, ctx->ring, avail - first);
        }
        ctx->readPos = (ctx->readPos + avail) % ctx->cap;
        ctx->count -= avail;
    }
    pthread_mutex_unlock(&ctx->mu);
    if (avail < need) {
        memset(dst + avail, 0, need - avail);
    }
    return noErr;
}

static uintptr_t linzhuoCAStartRender(uint32_t deviceID, double sampleRate) {
    if (sampleRate < 8000.0 || sampleRate > 384000.0) {
        sampleRate = 48000.0;
    }
    AudioComponentDescription desc = {
        kAudioUnitType_Output,
        kAudioUnitSubType_HALOutput,
        kAudioUnitManufacturer_Apple,
        0,
        0
    };
    AudioComponent comp = AudioComponentFindNext(NULL, &desc);
    if (!comp) {
        return 0;
    }
    AudioUnit unit = NULL;
    if (AudioComponentInstanceNew(comp, &unit) != noErr || !unit) {
        return 0;
    }
    UInt32 enableOutput = 1;
    UInt32 disableInput = 0;
    AudioUnitSetProperty(unit, kAudioOutputUnitProperty_EnableIO, kAudioUnitScope_Output, 0, &enableOutput, sizeof(enableOutput));
    AudioUnitSetProperty(unit, kAudioOutputUnitProperty_EnableIO, kAudioUnitScope_Input, 1, &disableInput, sizeof(disableInput));

    AudioDeviceID dev = (AudioDeviceID)deviceID;
    if (AudioUnitSetProperty(unit, kAudioOutputUnitProperty_CurrentDevice, kAudioUnitScope_Global, 0, &dev, sizeof(dev)) != noErr) {
        AudioComponentInstanceDispose(unit);
        return 0;
    }

    AudioStreamBasicDescription fmt;
    memset(&fmt, 0, sizeof(fmt));
    fmt.mSampleRate = sampleRate;
    fmt.mFormatID = kAudioFormatLinearPCM;
    fmt.mFormatFlags = kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked;
    fmt.mBitsPerChannel = 32;
    fmt.mChannelsPerFrame = 2;
    fmt.mBytesPerFrame = 8;
    fmt.mFramesPerPacket = 1;
    fmt.mBytesPerPacket = 8;
    if (AudioUnitSetProperty(unit, kAudioUnitProperty_StreamFormat, kAudioUnitScope_Input, 0, &fmt, sizeof(fmt)) != noErr) {
        AudioComponentInstanceDispose(unit);
        return 0;
    }

    LinzhuoCARender *ctx = (LinzhuoCARender *)calloc(1, sizeof(LinzhuoCARender));
    if (!ctx) {
        AudioComponentInstanceDispose(unit);
        return 0;
    }
    // 160ms ring buffer absorbs Wi-Fi jitter while keeping voice latency tight.
    ctx->cap = (size_t)(sampleRate * 0.16) * 8;
    if (ctx->cap < 8192) {
        ctx->cap = 8192;
    }
    ctx->ring = (uint8_t *)calloc(1, ctx->cap);
    if (!ctx->ring) {
        free(ctx);
        AudioComponentInstanceDispose(unit);
        return 0;
    }
    pthread_mutex_init(&ctx->mu, NULL);
    ctx->unit = unit;

    AURenderCallbackStruct cb = { linzhuoCARenderCallback, ctx };
    if (AudioUnitSetProperty(unit, kAudioUnitProperty_SetRenderCallback, kAudioUnitScope_Input, 0, &cb, sizeof(cb)) != noErr ||
        AudioUnitInitialize(unit) != noErr ||
        AudioOutputUnitStart(unit) != noErr) {
        AudioUnitUninitialize(unit);
        AudioComponentInstanceDispose(unit);
        pthread_mutex_destroy(&ctx->mu);
        free(ctx->ring);
        free(ctx);
        return 0;
    }
    ctx->running = 1;
    return (uintptr_t)ctx;
}

static void linzhuoCAWriteRender(uintptr_t handle, const uint8_t *data, size_t len) {
    if (handle == 0 || !data || len == 0) {
        return;
    }
    LinzhuoCARender *ctx = (LinzhuoCARender *)handle;
    pthread_mutex_lock(&ctx->mu);
    if (len >= ctx->cap) {
        data += (len - ctx->cap);
        len = ctx->cap;
        ctx->readPos = 0;
        ctx->writePos = 0;
        ctx->count = 0;
    } else if (ctx->count + len > ctx->cap) {
        size_t drop = (ctx->count + len) - ctx->cap;
        ctx->readPos = (ctx->readPos + drop) % ctx->cap;
        ctx->count -= drop;
    }
    size_t first = ctx->cap - ctx->writePos;
    if (first > len) {
        first = len;
    }
    memcpy(ctx->ring + ctx->writePos, data, first);
    if (len > first) {
        memcpy(ctx->ring, data + first, len - first);
    }
    ctx->writePos = (ctx->writePos + len) % ctx->cap;
    ctx->count += len;
    pthread_mutex_unlock(&ctx->mu);
}

static void linzhuoCAStopRender(uintptr_t handle) {
    if (handle == 0) {
        return;
    }
    LinzhuoCARender *ctx = (LinzhuoCARender *)handle;
    if (ctx->running) {
        AudioOutputUnitStop(ctx->unit);
        AudioUnitUninitialize(ctx->unit);
        ctx->running = 0;
    }
    if (ctx->unit) {
        AudioComponentInstanceDispose(ctx->unit);
        ctx->unit = NULL;
    }
    pthread_mutex_destroy(&ctx->mu);
    free(ctx->ring);
    free(ctx);
}
*/
import "C"

import (
	"unsafe"
)

type coreAudioDevice struct {
	ID             uint32
	UID            string
	Name           string
	InputChannels  int
	OutputChannels int
	SampleRate     int
}

func caListDevices() []coreAudioDevice {
	var raw *C.LinzhuoCADevice
	var count C.int
	if C.linzhuoCAListDevices(&raw, &count) != 0 || raw == nil || count <= 0 {
		return nil
	}
	defer C.linzhuoCAFreeDevices(raw, count)
	slice := unsafe.Slice(raw, int(count))
	out := make([]coreAudioDevice, 0, len(slice))
	for _, d := range slice {
		out = append(out, coreAudioDevice{
			ID:             uint32(d.id),
			UID:            C.GoString(d.uid),
			Name:           C.GoString(d.name),
			InputChannels:  int(d.inputChannels),
			OutputChannels: int(d.outputChannels),
			SampleRate:     int(d.sampleRate),
		})
	}
	return out
}

func caGetDefaultOutputDevice() uint32 {
	return uint32(C.linzhuoCAGetDefaultDevice(0))
}

func caGetDefaultInputDevice() uint32 {
	return uint32(C.linzhuoCAGetDefaultDevice(1))
}

func caSetDefaultOutputDevice(id uint32) bool {
	return C.linzhuoCASetDefaultDevice(0, C.uint32_t(id)) == 0
}

func caSetDefaultInputDevice(id uint32) bool {
	return C.linzhuoCASetDefaultDevice(1, C.uint32_t(id)) == 0
}

func caGetOutputMute(id uint32) (muted bool, supported bool) {
	rc := int(C.linzhuoCAGetOutputMute(C.uint32_t(id)))
	if rc < 0 {
		return false, false
	}
	return rc != 0, true
}

func caSetOutputMute(id uint32, mute bool) bool {
	v := C.int(0)
	if mute {
		v = 1
	}
	return C.linzhuoCASetOutputMute(C.uint32_t(id), v) == 0
}

func caGetOutputVolume(id uint32) (float32, bool) {
	v := float32(C.linzhuoCAGetOutputVolume(C.uint32_t(id)))
	if v < 0 {
		return 0, false
	}
	return v, true
}

func caSetOutputVolume(id uint32, vol float32) bool {
	return C.linzhuoCASetOutputVolume(C.uint32_t(id), C.float(vol)) == 0
}

type caRenderer struct {
	handle uintptr
}

func caStartRender(deviceID uint32, sampleRate int) (*caRenderer, bool) {
	h := uintptr(C.linzhuoCAStartRender(C.uint32_t(deviceID), C.double(sampleRate)))
	if h == 0 {
		return nil, false
	}
	return &caRenderer{handle: h}, true
}

func (r *caRenderer) Write(pcm []byte) {
	if r == nil || r.handle == 0 || len(pcm) == 0 {
		return
	}
	C.linzhuoCAWriteRender(C.uintptr_t(r.handle), (*C.uint8_t)(unsafe.Pointer(&pcm[0])), C.size_t(len(pcm)))
}

func (r *caRenderer) Close() {
	if r == nil || r.handle == 0 {
		return
	}
	C.linzhuoCAStopRender(C.uintptr_t(r.handle))
	r.handle = 0
}
