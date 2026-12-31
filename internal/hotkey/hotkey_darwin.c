#include "hotkey_darwin.h"
#include "_cgo_export.h"
#include <Carbon/Carbon.h>
#include <dispatch/dispatch.h>
#include <pthread.h>
#include <string.h>

// Carbon event handler for RegisterEventHotKey notifications.
#define LI_HOTKEY_SIGNATURE 0x4C6E496E // 'LnIn'

static EventHandlerRef g_hotkey_handler = NULL;
static CFMachPortRef g_hotkey_tap = NULL;

static OSStatus li_hotkey_event_handler(EventHandlerCallRef next, EventRef event, void *user_data) {
    EventHotKeyID hk;
    if (GetEventParameter(event, kEventParamDirectObject, typeEventHotKeyID, NULL, sizeof(hk), NULL, &hk) == noErr) {
        goHotkeyCarbon(hk.id);
    }
    return noErr;
}

static int li_hotkey_install_handler_main(void) {
    if (g_hotkey_handler != NULL) {
        return 0;
    }
    EventTypeSpec spec = { kEventClassKeyboard, kEventHotKeyPressed };
    OSStatus st = InstallEventHandler(GetApplicationEventTarget(), li_hotkey_event_handler, 1, &spec, NULL, &g_hotkey_handler);
    return (int)st;
}

typedef struct {
    int install;
    int unregister;
    uint32_t key_code;
    uint32_t mods;
    uint32_t id;
    uintptr_t ref;
    int status;
} li_hotkey_task;

static void li_hotkey_run_task(void *ctx) {
    li_hotkey_task *t = (li_hotkey_task *)ctx;
    if (t->install) {
        t->status = li_hotkey_install_handler_main();
        return;
    }
    if (t->unregister) {
        t->status = (int)UnregisterEventHotKey((EventHotKeyRef)t->ref);
        return;
    }
    EventHotKeyRef ref = NULL;
    EventHotKeyID hk;
    hk.signature = LI_HOTKEY_SIGNATURE;
    hk.id = t->id;
    OSStatus st = RegisterEventHotKey(t->key_code, t->mods, hk, GetApplicationEventTarget(), 0, &ref);
    t->status = (int)st;
    t->ref = (uintptr_t)ref;
}

// li_hotkey_dispatch runs task on the main thread, synchronously. Carbon's
// hotkey API is only reliable on the main thread, where the application event
// loop dispatches events.
static void li_hotkey_dispatch(li_hotkey_task *t) {
    if (pthread_main_np()) {
        li_hotkey_run_task(t);
        return;
    }
    dispatch_sync_f(dispatch_get_main_queue(), t, li_hotkey_run_task);
}

int li_hotkey_install_handler(void) {
    li_hotkey_task t;
    memset(&t, 0, sizeof(t));
    t.install = 1;
    li_hotkey_dispatch(&t);
    return t.status;
}

int li_hotkey_register(uint32_t key_code, uint32_t carbon_mods, uint32_t id, uintptr_t *out_ref) {
    li_hotkey_task t;
    memset(&t, 0, sizeof(t));
    t.key_code = key_code;
    t.mods = carbon_mods;
    t.id = id;
    li_hotkey_dispatch(&t);
    if (out_ref != NULL) {
        *out_ref = t.ref;
    }
    return t.status;
}

int li_hotkey_unregister(uintptr_t ref) {
    li_hotkey_task t;
    memset(&t, 0, sizeof(t));
    t.unregister = 1;
    t.ref = ref;
    li_hotkey_dispatch(&t);
    return t.status;
}

// CGEventTap callback. Key-down events are matched against the registered
// chords in Go; only a matched chord is suppressed (return NULL) so the
// system does not also act on it (for example switching input source). Every
// other event is returned unchanged.
static CGEventRef li_hotkey_tap_callback(CGEventTapProxy proxy, CGEventType type, CGEventRef event, void *refcon) {
    if (type == kCGEventTapDisabledByTimeout || type == kCGEventTapDisabledByUserInput) {
        if (g_hotkey_tap != NULL) {
            CGEventTapEnable(g_hotkey_tap, true);
        }
        goHotkeyTapDisabled((uint32_t)type);
        return event;
    }
    if (type == kCGEventKeyDown) {
        int64_t code = CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
        uint64_t flags = (uint64_t)CGEventGetFlags(event);
        int64_t autorepeat = CGEventGetIntegerValueField(event, kCGKeyboardEventAutorepeat);
        if (goHotkeyTapKey((uint32_t)code, flags, (uint32_t)autorepeat) != 0) {
            return NULL;
        }
    }
    return event;
}

CFMachPortRef li_hotkey_tap_create(int listen_only) {
    CGEventMask mask = CGEventMaskBit(kCGEventKeyDown);
    CGEventTapOptions options = listen_only ? kCGEventTapOptionListenOnly : kCGEventTapOptionDefault;
    CFMachPortRef tap = CGEventTapCreate(kCGSessionEventTap, kCGHeadInsertEventTap, options, mask, li_hotkey_tap_callback, NULL);
    if (tap != NULL) {
        g_hotkey_tap = tap;
    }
    return tap;
}

CFRunLoopSourceRef li_hotkey_tap_source(CFMachPortRef tap) {
    return CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0);
}

void li_hotkey_tap_enable(CFMachPortRef tap, int enabled) {
    if (tap != NULL) {
        CGEventTapEnable(tap, enabled != 0);
    }
}

void li_hotkey_tap_dispose(CFMachPortRef tap) {
    if (tap == NULL) {
        return;
    }
    if (g_hotkey_tap == tap) {
        g_hotkey_tap = NULL;
    }
    CFMachPortInvalidate(tap);
    CFRelease(tap);
}

void li_hotkey_source_dispose(CFRunLoopSourceRef source) {
    if (source != NULL) {
        CFRelease(source);
    }
}

CFRunLoopRef li_hotkey_runloop_add_source(CFRunLoopSourceRef source) {
    CFRunLoopRef rl = CFRunLoopGetCurrent();
    CFRunLoopAddSource(rl, source, kCFRunLoopCommonModes);
    return rl;
}

void li_hotkey_runloop_remove_source(CFRunLoopRef rl, CFRunLoopSourceRef source) {
    if (rl != NULL && source != NULL) {
        CFRunLoopRemoveSource(rl, source, kCFRunLoopCommonModes);
    }
}

void li_hotkey_runloop_run_step(double seconds) {
    CFRunLoopRunInMode(kCFRunLoopDefaultMode, seconds, false);
}

int li_hotkey_secure_input(void) {
    return IsSecureEventInputEnabled() ? 1 : 0;
}
