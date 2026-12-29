#ifndef LANINPUT_CAPTURE_H
#define LANINPUT_CAPTURE_H

#include <ApplicationServices/ApplicationServices.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdint.h>
#include <string.h>

// li_raw_event is a plain copy of the CGEvent fields the capture layer needs.
// Copying on the C side keeps the cgo boundary to one call per event.
typedef struct {
    uint32_t etype;
    uint16_t keycode;
    uint16_t button;
    uint32_t autorepeat;
    uint32_t continuous;
    uint64_t flags;
    double delta_x;
    double delta_y;
    double line_x;
    double line_y;
    double point_x;
    double point_y;
    uint32_t gesture_subtype;
    double gesture_value;
    uint32_t text_len;
    uint16_t text[8];
} li_raw_event;

CFMachPortRef li_tap_create(void);
CFRunLoopSourceRef li_tap_source(CFMachPortRef tap);
void li_tap_enable(CFMachPortRef tap, int enabled);
void li_tap_dispose(CFMachPortRef tap);
void li_source_dispose(CFRunLoopSourceRef source);
CFRunLoopRef li_runloop_add_source(CFRunLoopSourceRef source);
void li_runloop_remove_source(CFRunLoopRef rl, CFRunLoopSourceRef source);
void li_runloop_run_step(double seconds);
void li_read_raw(uintptr_t event, uint32_t type, li_raw_event *out);

int li_ax_trusted(void);
int li_ax_prompt(void);
int li_listen_preflight(void);
int li_listen_request(void);
int li_post_preflight(void);

void li_cursor_lock(void);
void li_cursor_unlock(void);

#endif
