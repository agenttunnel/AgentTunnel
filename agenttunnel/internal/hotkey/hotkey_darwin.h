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

// hotkey_pump receives and dispatches Carbon events for at most seconds, so a
// press reaches the hot key handler during the slice and Go regains control
// between slices.
void hotkey_pump(double seconds);

#endif
