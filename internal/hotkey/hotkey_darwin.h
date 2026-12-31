#ifndef LANINPUT_HOTKEY_H
#define LANINPUT_HOTKEY_H

#include <ApplicationServices/ApplicationServices.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdint.h>

// Carbon hotkeys. All three calls marshal themselves onto the main thread.
int li_hotkey_install_handler(void);
int li_hotkey_register(uint32_t key_code, uint32_t carbon_mods, uint32_t id, uintptr_t *out_ref);
int li_hotkey_unregister(uintptr_t ref);

// Session-level CGEventTap watcher.
CFMachPortRef li_hotkey_tap_create(int listen_only);
CFRunLoopSourceRef li_hotkey_tap_source(CFMachPortRef tap);
void li_hotkey_tap_enable(CFMachPortRef tap, int enabled);
void li_hotkey_tap_dispose(CFMachPortRef tap);
void li_hotkey_source_dispose(CFRunLoopSourceRef source);
CFRunLoopRef li_hotkey_runloop_add_source(CFRunLoopSourceRef source);
void li_hotkey_runloop_remove_source(CFRunLoopRef rl, CFRunLoopSourceRef source);
void li_hotkey_runloop_run_step(double seconds);

// li_hotkey_secure_input reports whether macOS Secure Event Input is enabled.
int li_hotkey_secure_input(void);

#endif
