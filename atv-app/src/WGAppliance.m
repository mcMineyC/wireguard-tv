// WireGuard TV appliance entry: main-menu icon, start-up, theme and debug-channel commands.

#import "WGHome.h"
#import "WGPortal.h"

@interface WGAppliance : FRKAppliance
@end

@implementation WGAppliance

+ (FRKApplianceConfig *)frkConfig {
    FRKApplianceConfig *c = [[FRKApplianceConfig alloc] init];
    c.name = @"WireGuard TV";
    c.identifier = @"wireguard-pairing";
    c.fallbackKey = @"com.wireguardtv.appliance.pairing";
    c.rootScreenClass = [WGHome class];
    return c;
}

@end

// Portal states to look at without a tunnel.
static NSDictionary *WGDemoState(NSString *name) {
    if ([name isEqualToString:@"connected"])
        return @{@"status": @"connected", @"router_enabled": @YES, @"dhcp_enabled": @YES, @"dhcp_active": @YES, @"dhcp_interface": @"en0",
                 @"peers": @[@{@"rx_bytes": @48234496, @"tx_bytes": @1310720}, @{@"rx_bytes": @20480, @"tx_bytes": @512}]};
    if ([name isEqualToString:@"failed"]) return @{@"status": @"failed", @"error": @"no handshake within 30s"};
    return @{@"status": name};
}

__attribute__((constructor))
static void WGInit(void) {
    @autoreleasepool {
        FRKConfig *config = [FRKConfig configWithAppName:@"WireGuardPairing"];
        config.displayName = @"WireGuard TV";
        if (!FRKRuntimeStart(config, nil)) return;
        WGHoldWiFi();
        [FRKTheme use:[FRKTheme tintedThemeWithAccent:FRKRGB(0xe83845)]];

        // FRKit/tools/drive.sh <ip> WireGuardPairing <out.jpg|-> ...: open | demo <connected|stopped|connecting|failed|unconfigured>
        [FRKDebug registerCommand:@"open" handler:^(NSArray *args) {
            [FRKApplicationStack() pushController:[[WGHome alloc] init]];
        }];
        [FRKDebug registerCommand:@"demo" handler:^(NSArray *args) {
            WGHome *home = [[WGHome alloc] init];
            home.wgDemo = WGDemoState(args.count ? args[0] : @"connected");
            [FRKApplicationStack() pushController:home];
        }];
    }
}
