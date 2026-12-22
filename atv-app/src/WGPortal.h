// The local config portal (portal/): its loopback API on port 8766, and starting it.

#import "FRKit.h"

// Always on the main queue. `status` is 0 when the portal can't be reached. `message` is nil for a 2xx reply,
// else the portal's own error text or the network error (it may still be nil).
typedef void (^WGPortalDone)(NSData *data, NSInteger status, NSString *message);

@interface WGPortal : NSObject
+ (void)request:(NSString *)method path:(NSString *)path body:(id)body timeout:(NSTimeInterval)timeout done:(WGPortalDone)done;
// Runs the setuid launcher, which starts the portal as root. Returns an error text, or nil when it was started.
+ (NSString *)launch;
@end

NSString *WGFormatBytes(unsigned long long bytes);

// Router mode: Wi-Fi stays on with a cable connected, and the portal starts with the Apple TV. Call once.
void WGHoldWiFi(void);
