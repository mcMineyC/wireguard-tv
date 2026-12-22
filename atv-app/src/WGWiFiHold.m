// Router mode: keeps AppleTV.app from turning Wi-Fi off, and starts the portal with the Apple TV.
//
// AppleTV.app calls +[BRAirportManager setAirportEnabled:NO] when Ethernet gets a link. Router mode needs both: Wi-Fi
// is the uplink, the clients are on Ethernet. While router mode is on, the call is passed on as YES.

#import "WGPortal.h"
#import <objc/runtime.h>
#import <unistd.h>

// The portal creates this while router mode is wanted (portal/main.go).
static const char *const kRouterWanted = "/var/mobile/Library/Preferences/WireGuardTV-router";

static void (*originalSetAirport)(id, SEL, BOOL);

static void WGSetAirportEnabled(id self, SEL _cmd, BOOL enabled) {
    if (!enabled && access(kRouterWanted, F_OK) == 0) {
        FRKLog(@"router mode: kept Wi-Fi on");
        enabled = YES;
    }
    originalSetAirport(self, _cmd, enabled);
}

void WGHoldWiFi(void) {
    Class c = objc_getClass("BRAirportManager");
    SEL selector = sel_registerName("setAirportEnabled:");
    Method m = c ? class_getClassMethod(c, selector) : NULL;
    if (!m && c) m = class_getInstanceMethod(c, selector);
    if (m) originalSetAirport = (void (*)(id, SEL, BOOL))method_setImplementation(m, (IMP)WGSetAirportEnabled);
    else FRKLog(@"router mode: setAirportEnabled: not found, Wi-Fi will drop when a cable is connected");
    if (access(kRouterWanted, F_OK) == 0) [WGPortal launch];
}
