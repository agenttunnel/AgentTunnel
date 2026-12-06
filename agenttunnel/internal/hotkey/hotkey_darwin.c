//go:build darwin

#include <Carbon/Carbon.h>
#include <pthread.h>
#include <stddef.h>

#include "hotkey_darwin.h"

// The Go callback for a press. Declared here because this file is compiled as
// part of the package's C code, separate from the Go bindings.
extern void goHotkeyPressed(void);

static EventHandlerRef gHandler = NULL;

// hotkeyHandler is the one Carbon handler for every press; it forwards the
// event into Go.
static OSStatus hotkeyHandler(EventHandlerCallRef next, EventRef event, void *userData) {
	EventHotKeyID id;
	if (GetEventParameter(event, kEventParamDirectObject, typeEventHotKeyID,
	                      NULL, sizeof(id), NULL, &id) == noErr) {
		goHotkeyPressed();
	}
	return noErr;
}

int hotkey_is_main_thread(void) { return pthread_main_np() != 0; }

void hotkey_adopt_gui(void) {
	ProcessSerialNumber psn = {0, kCurrentProcess};
	// Accessory: participates in the window server, but has no Dock icon, menu
	// bar, or Cmd+Tab entry. The daemon stays a background service.
	TransformProcessType(&psn, kProcessTransformToUIElementApplication);
}

int hotkey_register_option_t(EventHotKeyRef *out) {
	if (gHandler == NULL) {
		EventTypeSpec spec = { kEventClassKeyboard, kEventHotKeyPressed };
		InstallApplicationEventHandler(&hotkeyHandler, 1, &spec, NULL, &gHandler);
	}
	EventHotKeyID id;
	id.signature = 'ATgs';
	id.id = 1;
	// kVK_ANSI_T = 17; optionKey = 0x0800 is Carbon's classic modifier mask.
	return (int)RegisterEventHotKey(17, 0x0800, id, GetApplicationEventTarget(), 0, out);
}

int hotkey_unregister(EventHotKeyRef ref) {
	if (ref == NULL) {
		return 0;
	}
	return (int)UnregisterEventHotKey(ref);
}

void hotkey_pump(double seconds) {
	// A bare CFRunLoopRunInMode only queues kEventHotKeyPressed: Carbon events
	// reach InstallApplicationEventHandler's handler only once something pulls
	// them off the queue and dispatches them. RunApplicationEventLoop did that
	// and is gone on 64-bit, so do it by hand. ReceiveNextEvent blocks for at
	// most seconds, so the loop idles instead of spinning.
	EventRef event;
	if (ReceiveNextEvent(0, NULL, seconds, true, &event) == noErr) {
		SendEventToEventTarget(event, GetEventDispatcherTarget());
		ReleaseEvent(event);
	}
}
