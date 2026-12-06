#ifndef AGENTTUNNEL_HOTKEY_DARWIN_H
#define AGENTTUNNEL_HOTKEY_DARWIN_H

#include <Carbon/Carbon.h>

// hotkey_is_main_thread reports whether the caller runs on the process's main
// OS thread. Only that thread owns the run loop Carbon dispatches on; a binding
// made elsewhere registers successfully and then never receives a press.
int hotkey_is_main_thread(void);

// hotkey_adopt_gui makes a daemon process a participant in the window server.
//
// Carbon hot keys dispatch through the application event target's connection to
// the window server. A plain CLI process registers fine but never receives
// kEventHotKeyPressed, because it has no such connection. TransformProcessType
// to a background (accessory) application creates one — no Dock icon, no menu
// bar — which is what lets atd own the shortcut.
void hotkey_adopt_gui(void);

// The Carbon hot key that summons the AgentTunnel launcher: Option+T.
int hotkey_register_option_t(EventHotKeyRef *out);

int hotkey_unregister(EventHotKeyRef ref);

// hotkey_pump runs the main run loop for at most seconds, so Carbon delivers
// kEventHotKeyPressed during the slice and Go regains control between slices.
// result receives the CFRunLoopRunResult; 1 (kCFRunLoopRunFinished) means the
// loop had no sources and came back immediately.
void hotkey_pump(double seconds, int *result);

#endif
