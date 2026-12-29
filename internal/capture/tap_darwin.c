#include "tap_darwin.h"
#include "_cgo_export.h"

static CFMachPortRef g_tap = NULL;

// LI_EVENT_GESTURE is the undocumented Quartz gesture event type (29). It
// carries trackpad pinch/rotate gestures that have no public CGEventType name.
#define LI_EVENT_GESTURE 29
// Private CGEvent field IDs used by gesture events: 110 is the HID subtype
// (8 = zoom/magnify) and 113 is the magnification delta.
#define LI_GESTURE_FIELD_SUBTYPE 110
#define LI_GESTURE_FIELD_ZOOM 113

// li_tap_callback intercepts every event in the mask and suppresses local
// delivery by returning NULL. Events are handed to Go, which forwards them to
// the paired Windows receiver while remote control is active.
static CGEventRef li_tap_callback(CGEventTapProxy proxy, CGEventType type, CGEventRef event, void *refcon) {
    if (type == kCGEventTapDisabledByTimeout || type == kCGEventTapDisabledByUserInput) {
        // The system disabled the tap (usually because a callback was slow).
        // Re-enable it so control recovers without restarting the app.
        if (g_tap != NULL) {
            CGEventTapEnable(g_tap, true);
        }
        return NULL;
    }
    goTapCallback((uintptr_t)proxy, (uint32_t)type, (uintptr_t)event, (uintptr_t)refcon);
    return NULL;
}

CFMachPortRef li_tap_create(void) {
    CGEventMask mask = 0;
    mask |= CGEventMaskBit(kCGEventKeyDown);
    mask |= CGEventMaskBit(kCGEventKeyUp);
    mask |= CGEventMaskBit(kCGEventFlagsChanged);
    mask |= CGEventMaskBit(kCGEventMouseMoved);
    mask |= CGEventMaskBit(kCGEventLeftMouseDown);
    mask |= CGEventMaskBit(kCGEventLeftMouseUp);
    mask |= CGEventMaskBit(kCGEventRightMouseDown);
    mask |= CGEventMaskBit(kCGEventRightMouseUp);
    mask |= CGEventMaskBit(kCGEventOtherMouseDown);
    mask |= CGEventMaskBit(kCGEventOtherMouseUp);
    mask |= CGEventMaskBit(kCGEventLeftMouseDragged);
    mask |= CGEventMaskBit(kCGEventRightMouseDragged);
    mask |= CGEventMaskBit(kCGEventOtherMouseDragged);
    mask |= CGEventMaskBit(kCGEventScrollWheel);
    // Include gesture events so trackpad pinch can be forwarded as zoom.
    mask |= CGEventMaskBit((CGEventType)LI_EVENT_GESTURE);

    // An active tap (kCGEventTapOptionDefault) at the session level can
    // suppress events and requires Accessibility permission.
    CFMachPortRef tap = CGEventTapCreate(kCGSessionEventTap,
                                         kCGHeadInsertEventTap,
                                         kCGEventTapOptionDefault,
                                         mask,
                                         li_tap_callback,
                                         NULL);
    g_tap = tap;
    return tap;
}

CFRunLoopSourceRef li_tap_source(CFMachPortRef tap) {
    return CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0);
}

void li_tap_enable(CFMachPortRef tap, int enabled) {
    if (tap != NULL) {
        CGEventTapEnable(tap, enabled != 0);
    }
}

void li_tap_dispose(CFMachPortRef tap) {
    if (tap == NULL) {
        return;
    }
    if (g_tap == tap) {
        g_tap = NULL;
    }
    CFMachPortInvalidate(tap);
    CFRelease(tap);
}

void li_source_dispose(CFRunLoopSourceRef source) {
    if (source != NULL) {
        CFRelease(source);
    }
}

CFRunLoopRef li_runloop_add_source(CFRunLoopSourceRef source) {
    CFRunLoopRef rl = CFRunLoopGetCurrent();
    CFRunLoopAddSource(rl, source, kCFRunLoopCommonModes);
    return rl;
}

void li_runloop_remove_source(CFRunLoopRef rl, CFRunLoopSourceRef source) {
    if (rl != NULL && source != NULL) {
        CFRunLoopRemoveSource(rl, source, kCFRunLoopCommonModes);
    }
}

// li_runloop_run_step runs the current thread's run loop for at most `seconds`,
// processing tap events as they arrive. Running in short slices lets the Go
// worker check its stop flag without calling CFRunLoopStop from another thread.
void li_runloop_run_step(double seconds) {
    CFRunLoopRunInMode(kCFRunLoopDefaultMode, seconds, false);
}

void li_read_raw(uintptr_t event_ptr, uint32_t type, li_raw_event *out) {
    memset(out, 0, sizeof(*out));
    out->etype = type;
    CGEventRef event = (CGEventRef)event_ptr;
    if (event == NULL) {
        return;
    }
    out->flags = (uint64_t)CGEventGetFlags(event);
    out->keycode = (uint16_t)CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
    out->autorepeat = (uint32_t)CGEventGetIntegerValueField(event, kCGKeyboardEventAutorepeat);
    out->button = (uint16_t)CGEventGetIntegerValueField(event, kCGMouseEventButtonNumber);
    out->delta_x = (double)CGEventGetIntegerValueField(event, kCGMouseEventDeltaX);
    out->delta_y = (double)CGEventGetIntegerValueField(event, kCGMouseEventDeltaY);
    if (type == kCGEventScrollWheel) {
        out->line_y = (double)CGEventGetIntegerValueField(event, kCGScrollWheelEventDeltaAxis1);
        out->line_x = (double)CGEventGetIntegerValueField(event, kCGScrollWheelEventDeltaAxis2);
        out->point_y = (double)CGEventGetIntegerValueField(event, kCGScrollWheelEventPointDeltaAxis1);
        out->point_x = (double)CGEventGetIntegerValueField(event, kCGScrollWheelEventPointDeltaAxis2);
        out->continuous = (uint32_t)CGEventGetIntegerValueField(event, kCGScrollWheelEventIsContinuous);
    }
    if (type == LI_EVENT_GESTURE) {
        out->gesture_subtype = (uint32_t)CGEventGetIntegerValueField(event, (CGEventField)LI_GESTURE_FIELD_SUBTYPE);
        out->gesture_value = CGEventGetDoubleValueField(event, (CGEventField)LI_GESTURE_FIELD_ZOOM);
    }
    if (type == kCGEventKeyDown) {
        UniChar buf[8];
        UniCharCount len = 0;
        CGEventKeyboardGetUnicodeString(event, 8, &len, buf);
        if (len > 8) {
            len = 8;
        }
        out->text_len = (uint32_t)len;
        for (UniCharCount i = 0; i < len; i++) {
            out->text[i] = (uint16_t)buf[i];
        }
    }
}

int li_ax_trusted(void) {
    return AXIsProcessTrusted() ? 1 : 0;
}

int li_ax_prompt(void) {
    CFStringRef keys[1] = { kAXTrustedCheckOptionPrompt };
    CFBooleanRef vals[1] = { kCFBooleanTrue };
    CFDictionaryRef opts = CFDictionaryCreate(kCFAllocatorDefault,
                                              (const void **)keys,
                                              (const void **)vals,
                                              1,
                                              &kCFTypeDictionaryKeyCallBacks,
                                              &kCFTypeDictionaryValueCallBacks);
    Boolean trusted = AXIsProcessTrustedWithOptions(opts);
    CFRelease(opts);
    return trusted ? 1 : 0;
}

int li_listen_preflight(void) {
    return CGPreflightListenEventAccess() ? 1 : 0;
}

int li_listen_request(void) {
    return CGRequestListenEventAccess() ? 1 : 0;
}

int li_post_preflight(void) {
    return CGPreflightPostEventAccess() ? 1 : 0;
}

void li_cursor_lock(void) {
    // Detach the cursor from mouse movement so the local pointer stays put
    // while relative deltas are forwarded, then hide it.
    CGAssociateMouseAndMouseCursorPosition(false);
    CGDisplayHideCursor(kCGDirectMainDisplay);
}

void li_cursor_unlock(void) {
    CGDisplayShowCursor(kCGDirectMainDisplay);
    CGAssociateMouseAndMouseCursorPosition(true);
}
