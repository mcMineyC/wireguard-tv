// WGHome: the app's only screen. It polls the portal's state and shows the matching rows:
//   no config or a failed attempt   the pairing QR code and instructions
//   connecting                      a note
//   connected                       peer byte counters, tunnel, router mode, DHCP server, delete
//   stopped                         start, delete

#import "FRKit.h"

@interface WGHome : FRKListScreen
// Debug: show this portal state (as /state returns it) instead of polling.
@property (nonatomic, copy) NSDictionary *wgDemo;
@end
