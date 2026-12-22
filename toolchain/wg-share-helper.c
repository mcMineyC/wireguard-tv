// Holds the network set-up of router mode for as long as it runs. The portal starts it as root.
//
//   wg-share-helper            hold: Ethernet has 10.77.0.1/24 and no DHCP client, Wi-Fi stays joined
//   wg-share-helper restore    undo what a killed helper left behind
//
// AppleTV.app turns Wi-Fi off when Ethernet gets a link. The app side of WireGuardTV stops that (WGWiFiHold.m);
// this rejoins the saved network when Wi-Fi is off anyway, such as after a boot with the cable connected.
// Ends and restores Ethernet on SIGTERM, or when the portal is gone.

#include <sys/socket.h>
#include <dlfcn.h>
#include <ifaddrs.h>
#include <signal.h>
#include <stdio.h>
#include <time.h>
#include <unistd.h>
#include <CoreFoundation/CoreFoundation.h>

#define WIRED "en0"
#define WIFI "en1"
#define JOURNAL "/var/run/wg-share-helper.en0.plist"
#define REJOIN_SECONDS 15

// Not in the iOS headers.
typedef const struct __SCDynamicStore *StoreRef;
static StoreRef (*StoreCreate)(CFAllocatorRef, CFStringRef, void *, void *);
static CFPropertyListRef (*StoreCopyValue)(StoreRef, CFStringRef);
static Boolean (*StoreSetValue)(StoreRef, CFStringRef, CFPropertyListRef);
static CFArrayRef (*StoreCopyKeyList)(StoreRef, CFStringRef);

static void *(*ManagerCreate)(CFAllocatorRef, int);
static void (*ManagerSchedule)(void *, CFRunLoopRef, CFStringRef);
static void (*ManagerEnable)(void *);
static CFArrayRef (*ManagerCopyDevices)(void *);
static CFArrayRef (*ManagerCopyNetworks)(void *);
static int (*DeviceScan)(void *, CFDictionaryRef, void *, void *);
static int (*DeviceAssociate)(void *, void *, void *, void *);
static CFStringRef (*NetworkSSID)(void *);

static StoreRef store;
static CFStringRef wiredKey;
static CFDictionaryRef wanted;
static void *manager;
static time_t lastJoin;
static int wifiDownTicks;
static pid_t portal;
static volatile sig_atomic_t stopping;

// The SDK has no strcmp for armv7.
static int same(const char *a, const char *b) {
    while (*a && *a == *b) { a++; b++; }
    return *a == *b;
}

static void say(const char *text) { printf("share helper: %s\n", text); fflush(stdout); }
static void onSignal(int s) { (void)s; stopping = 1; }

static int load(void) {
    void *sc = dlopen("/System/Library/Frameworks/SystemConfiguration.framework/SystemConfiguration", RTLD_NOW);
    void *wifi = dlopen("/System/Library/PrivateFrameworks/MobileWiFi.framework/MobileWiFi", RTLD_NOW);
    if (!sc || !wifi) return 0;
#define GET(lib, var, name) if (!(*(void **)&var = dlsym(lib, name))) return 0
    GET(sc, StoreCreate, "SCDynamicStoreCreate");
    GET(sc, StoreCopyValue, "SCDynamicStoreCopyValue");
    GET(sc, StoreSetValue, "SCDynamicStoreSetValue");
    GET(sc, StoreCopyKeyList, "SCDynamicStoreCopyKeyList");
    GET(wifi, ManagerCreate, "WiFiManagerClientCreate");
    GET(wifi, ManagerSchedule, "WiFiManagerClientScheduleWithRunLoop");
    GET(wifi, ManagerEnable, "WiFiManagerClientEnable");
    GET(wifi, ManagerCopyDevices, "WiFiManagerClientCopyDevices");
    GET(wifi, ManagerCopyNetworks, "WiFiManagerClientCopyNetworks");
    GET(wifi, DeviceScan, "WiFiDeviceClientScanAsync");
    GET(wifi, DeviceAssociate, "WiFiDeviceClientAssociateAsync");
    GET(wifi, NetworkSSID, "WiFiNetworkGetSSID");
    return 1;
}

// ---- Ethernet: replace the service's IPv4 set-up in the running system. The saved preferences stay as they are. ----

// Setup:/Network/Service/<id>/IPv4 of the service on WIRED.
static CFStringRef copyWiredKey(void) {
    CFStringRef found = NULL;
    CFArrayRef keys = StoreCopyKeyList(store, CFSTR("Setup:/Network/Service/[^/]+/Interface"));
    for (CFIndex i = 0; keys && !found && i < CFArrayGetCount(keys); i++) {
        CFStringRef key = CFArrayGetValueAtIndex(keys, i);
        CFDictionaryRef value = StoreCopyValue(store, key);
        if (value && CFGetTypeID(value) == CFDictionaryGetTypeID()) {
            CFStringRef device = CFDictionaryGetValue(value, CFSTR("DeviceName"));
            if (device && CFEqual(device, CFSTR(WIRED))) {
                CFMutableStringRef k = CFStringCreateMutableCopy(NULL, 0, key);
                CFStringFindAndReplace(k, CFSTR("/Interface"), CFSTR("/IPv4"), CFRangeMake(0, CFStringGetLength(k)), 0);
                found = k;
            }
        }
        if (value) CFRelease(value);
    }
    if (keys) CFRelease(keys);
    return found;
}

static CFDictionaryRef dictionary(const void **keys, const void **values, CFIndex n) {
    return CFDictionaryCreate(NULL, keys, values, n, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
}

static void saveJournal(CFPropertyListRef value) {
    CFDataRef data = CFPropertyListCreateData(NULL, value, kCFPropertyListXMLFormat_v1_0, 0, NULL);
    FILE *f = data ? fopen(JOURNAL, "w") : NULL;
    if (f) {
        fwrite(CFDataGetBytePtr(data), 1, CFDataGetLength(data), f);
        fclose(f);
    }
    if (data) CFRelease(data);
}

static CFPropertyListRef copyJournal(void) {
    char buffer[4096];
    FILE *f = fopen(JOURNAL, "r");
    if (!f) return NULL;
    size_t n = fread(buffer, 1, sizeof buffer, f);
    fclose(f);
    CFDataRef data = CFDataCreate(NULL, (const UInt8 *)buffer, n);
    CFPropertyListRef value = CFPropertyListCreateWithData(NULL, data, 0, NULL, NULL);
    CFRelease(data);
    if (value && CFGetTypeID(value) != CFDictionaryGetTypeID()) { CFRelease(value); value = NULL; }
    return value;
}

static void holdWired(void) {
    CFPropertyListRef now = StoreCopyValue(store, wiredKey);
    if (!now || !CFEqual(now, wanted)) {
        if (access(JOURNAL, F_OK) != 0) {
            const void *k[] = {CFSTR("ConfigMethod")}, *v[] = {CFSTR("DHCP")};
            CFDictionaryRef dhcp = dictionary(k, v, 1);
            saveJournal(now ? now : dhcp);
            CFRelease(dhcp);
        }
        say(StoreSetValue(store, wiredKey, wanted) ? "Ethernet set to 10.77.0.1" : "could not set the Ethernet address");
    }
    if (now) CFRelease(now);
}

static void restoreWired(void) {
    CFPropertyListRef before = copyJournal();
    if (!before) return;
    if (StoreSetValue(store, wiredKey, before)) { unlink(JOURNAL); say("Ethernet set-up restored"); }
    else say("could not restore the Ethernet set-up");
    CFRelease(before);
}

// ---- Wi-Fi ----
static int hasIPv4(const char *name) {
    struct ifaddrs *all, *i;
    int found = 0;
    if (getifaddrs(&all) != 0) return 0;
    for (i = all; i; i = i->ifa_next)
        if (i->ifa_addr && i->ifa_addr->sa_family == AF_INET && same(i->ifa_name, name)) found = 1;
    freeifaddrs(all);
    return found;
}

static void onJoined(void *device, void *network, CFDictionaryRef info, int error, void *token) {
    (void)device; (void)network; (void)info; (void)token;
    say(error ? "joining Wi-Fi failed; trying again" : "joined Wi-Fi");
}

static void onScanned(void *device, CFArrayRef results, int error, void *token) {
    (void)token;
    CFArrayRef known = ManagerCopyNetworks(manager);
    int joining = 0;
    for (CFIndex i = 0; !error && known && results && !joining && i < CFArrayGetCount(known); i++) {
        void *saved = (void *)CFArrayGetValueAtIndex(known, i);
        CFStringRef name = NetworkSSID(saved);
        for (CFIndex j = 0; name && !joining && j < CFArrayGetCount(results); j++) {
            CFStringRef other = NetworkSSID((void *)CFArrayGetValueAtIndex(results, j));
            if (other && CFEqual(name, other)) {
                joining = 1;
                DeviceAssociate(device, saved, onJoined, NULL);
            }
        }
    }
    if (!joining) say("no saved Wi-Fi network in range");
    if (known) CFRelease(known);
}

static void holdWiFi(void) {
    if (hasIPv4(WIFI)) { wifiDownTicks = 0; return; }
    if (++wifiDownTicks < 2 || time(NULL) - lastJoin < REJOIN_SECONDS) return;
    lastJoin = time(NULL);
    if (!manager) {
        manager = ManagerCreate(kCFAllocatorDefault, 0);
        if (!manager) { say("no access to the Wi-Fi manager"); return; }
        ManagerSchedule(manager, CFRunLoopGetCurrent(), kCFRunLoopDefaultMode);
    }
    ManagerEnable(manager);
    CFArrayRef devices = ManagerCopyDevices(manager);
    if (devices && CFArrayGetCount(devices)) {
        say("Wi-Fi is off; rejoining");
        CFDictionaryRef options = dictionary(NULL, NULL, 0);
        DeviceScan((void *)CFArrayGetValueAtIndex(devices, 0), options, onScanned, NULL);
        CFRelease(options);
    } else {
        say("no Wi-Fi device yet");
    }
    // `devices` is not released: the scan and join callbacks use the device.
}

static void tick(CFRunLoopTimerRef timer, void *info) {
    (void)timer; (void)info;
    if (stopping || getppid() != portal) { CFRunLoopStop(CFRunLoopGetCurrent()); return; }
    holdWired();
    holdWiFi();
}

int main(int argc, char **argv) {
    portal = getppid();
    if (!load()) { say("a system library is missing"); return 1; }
    store = StoreCreate(NULL, CFSTR("wg-share-helper"), NULL, NULL);
    wiredKey = store ? copyWiredKey() : NULL;
    if (!wiredKey) { say("no Ethernet service"); return 1; }
    if (argc > 1 && same(argv[1], "restore")) { restoreWired(); return 0; }

    signal(SIGTERM, onSignal);
    signal(SIGINT, onSignal);
    signal(SIGHUP, SIG_IGN);
    CFStringRef address = CFSTR("10.77.0.1"), mask = CFSTR("255.255.255.0");
    CFArrayRef addresses = CFArrayCreate(NULL, (const void **)&address, 1, &kCFTypeArrayCallBacks);
    CFArrayRef masks = CFArrayCreate(NULL, (const void **)&mask, 1, &kCFTypeArrayCallBacks);
    const void *k[] = {CFSTR("ConfigMethod"), CFSTR("Addresses"), CFSTR("SubnetMasks")};
    const void *v[] = {CFSTR("Manual"), addresses, masks};
    wanted = dictionary(k, v, 3);

    CFRunLoopTimerRef timer = CFRunLoopTimerCreate(NULL, CFAbsoluteTimeGetCurrent(), 1, 0, 0, tick, NULL);
    CFRunLoopAddTimer(CFRunLoopGetCurrent(), timer, kCFRunLoopDefaultMode);
    CFRunLoopRun();
    restoreWired();
    return 0;
}
