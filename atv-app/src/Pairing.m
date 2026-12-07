#import <UIKit/UIKit.h>
#import <QuartzCore/QuartzCore.h>
#import <objc/runtime.h>
#import <spawn.h>
#import <string.h>
#import "BackRow.h"

static BOOL WGReady;
extern char **environ;

@implementation BRControl
- (BOOL)brEventAction:(BREvent *)event { return NO; }
- (void)layoutSubcontrols {}
@end

@implementation BRController
- (id)init { return [super init]; }
- (void)wasPushed {}
- (void)wasPopped {}
- (void)wasExhumed {}
- (BOOL)recreateOnReselect { return NO; }
@end

@implementation BRApplianceInfo
- (NSString *)key { return nil; }
- (NSString *)name { return nil; }
- (NSDictionary *)info { return nil; }
@end

@implementation BRBaseAppliance
- (id)init { return [super init]; }
- (id)initWithApplianceInfo:(id)info { return [super init]; }
- (id)applianceInfo { return nil; }
@end

static BOOL WGReparent(void *classSymbol, void *metaSymbol, const char *name, const char *superName) {
    Class realSuper = objc_getClass(superName);
    if (!realSuper) {
        NSLog(@"[WireGuardPairing] BackRow class not found: %s", superName);
        return NO;
    }
    ((void **)classSymbol)[1] = (__bridge void *)realSuper;
    ((void **)metaSymbol)[1] = (__bridge void *)object_getClass(realSuper);
    return YES;
}

#define WG_REPARENT(cls, sup) do { \
    extern void *wg_c_##cls __asm("_OBJC_CLASS_$_" #cls); \
    extern void *wg_m_##cls __asm("_OBJC_METACLASS_$_" #cls); \
    ready &= WGReparent(&wg_c_##cls, &wg_m_##cls, #cls, #sup); \
} while (0)

__attribute__((constructor)) static void WGInitializeBackRowClasses(void) {
    @autoreleasepool {
        BOOL ready = YES;
        WG_REPARENT(WGPairApplianceInfo, BRApplianceInfo);
        WG_REPARENT(WGPairAppliance, BRBaseAppliance);
        WG_REPARENT(WGPairController, BRController);
        WG_REPARENT(WGPairPlaceholder, BRController);
        WGReady = ready;
    }
}

@interface WGPairApplianceInfo : BRApplianceInfo
@end

@implementation WGPairApplianceInfo
- (NSString *)key { return @"com.wireguardtv.appliance.pairing"; }
- (NSString *)name { return @"WireGuard TV"; }
@end

@interface WGPairPlaceholder : BRController
@end

@interface WGPairController : BRController {
    UIView *_root;
    CALayer *_host;
    UIImageView *_qrImage;
    UILabel *_qrPlaceholder;
    UILabel *_statusLabel;
    UILabel *_titleLabel;
    UILabel *_subtitleLabel;
    UILabel *_instructionsLabel;
    UILabel *_hintLabel;
    UILabel *_remoteHintLabel;
    UILabel *_statsLabel;
    UIButton *_stopButton;
    UIButton *_restartButton;
    UIButton *_startButton;
    UIButton *_deleteButton;
    UIButton *_routerButton;
    UIButton *_dhcpButton;
    UIView *_messageOverlay;
    UILabel *_messageTitle;
    UILabel *_messageBody;
    NSString *_portalState;
    NSString *_dhcpInterface;
    NSString *_dhcpError;
    NSURLSessionDataTask *_request;
    NSURLSessionDataTask *_statusRequest;
    NSTimer *_pollTimer;
    NSUInteger _requestGeneration;
    BOOL _informationPage;
    BOOL _failurePresented;
    BOOL _portalLaunchAttempted;
    BOOL _initialStatusLoaded;
    BOOL _routerModeEnabled;
    BOOL _dhcpModeEnabled;
    BOOL _messageVisible;
    NSUInteger _selectedInfoAction;
}
- (void)refreshPairingQR;
- (void)refreshStatus;
- (void)startPortalIfNeeded;
- (void)startTunnel;
- (void)stopTunnel;
- (void)restartTunnel;
- (void)toggleRouterMode;
- (void)toggleDHCPMode;
- (void)deleteConfiguration;
- (void)updateInformationActionSelection;
- (void)showInformationPageWithPeers:(NSArray *)peers statsError:(NSString *)statsError;
- (void)showCheckingPage;
- (void)showConnectingPage;
- (void)showPortalPage;
- (void)showMessageWithTitle:(NSString *)title message:(NSString *)message;
- (void)dismissMessage;
@end

static CGSize WGScreenSize(void) {
    CGRect frame = [WGBR(BRWindow) interfaceFrame];
    if (frame.size.width < 100 || frame.size.height < 100)
        frame = [UIScreen mainScreen].bounds;
    return frame.size;
}

static UIFont *WGFont(CGFloat size, BOOL bold) {
    NSString *name = bold ? @"HelveticaNeue-Medium" : @"HelveticaNeue";
    return [UIFont fontWithName:name size:size] ?: [UIFont systemFontOfSize:size];
}

static UILabel *WGLabel(CGFloat size, BOOL bold, UIColor *color) {
    UILabel *label = [[UILabel alloc] initWithFrame:CGRectZero];
    label.font = WGFont(size, bold);
    label.textColor = color;
    label.backgroundColor = [UIColor clearColor];
    label.numberOfLines = 0;
    label.lineBreakMode = NSLineBreakByWordWrapping;
    return label;
}

static NSString *WGFormatBytes(unsigned long long bytes) {
    static const char *units[] = {"B", "KB", "MB", "GB", "TB"};
    double value = (double)bytes;
    NSUInteger unit = 0;
    while (value >= 1024.0 && unit < 4) {
        value /= 1024.0;
        ++unit;
    }
    if (unit == 0) return [NSString stringWithFormat:@"%llu B", bytes];
    return [NSString stringWithFormat:@"%.1f %s", value, units[unit]];
}

@implementation WGPairController

- (id)init {
    if ((self = [super init])) {
        CGSize size = WGScreenSize();
        self.backgroundColor = [UIColor colorWithRed:0.10 green:0.025 blue:0.035 alpha:1];
        self.opaque = YES;

        _root = [[UIView alloc] initWithFrame:(CGRect){CGPointZero, size}];
        _root.backgroundColor = self.backgroundColor;
        _root.clipsToBounds = YES;
        _host = [CALayer layer];
        _host.frame = _root.bounds;
        [_host addSublayer:_root.layer];
        [self.layer addSublayer:_host];

        CGFloat scale = size.height / 720.0;
        _titleLabel = WGLabel(40 * scale, YES, [UIColor whiteColor]);
        _titleLabel.text = @"WireGuard setup";
        _titleLabel.frame = CGRectMake(112 * scale, 54 * scale, size.width - 224 * scale, 58 * scale);
        [_root addSubview:_titleLabel];

        _subtitleLabel = WGLabel(20 * scale, NO, [UIColor colorWithWhite:0.72 alpha:1]);
        _subtitleLabel.text = @"Pair this Apple TV with the phone upload portal";
        _subtitleLabel.frame = CGRectMake(114 * scale, 112 * scale, size.width - 228 * scale, 34 * scale);
        [_root addSubview:_subtitleLabel];

        CGFloat qrSize = 340 * scale;
        CGRect qrFrame = CGRectMake(112 * scale, 190 * scale, qrSize, qrSize);
        _qrImage = [[UIImageView alloc] initWithFrame:qrFrame];
        _qrImage.backgroundColor = [UIColor whiteColor];
        _qrImage.contentMode = UIViewContentModeScaleAspectFit;
        _qrImage.layer.cornerRadius = 4 * scale;
        _qrImage.clipsToBounds = YES;
        [_root addSubview:_qrImage];

        _qrPlaceholder = WGLabel(19 * scale, NO, [UIColor colorWithWhite:0.22 alpha:1]);
        _qrPlaceholder.text = @"Waiting for pairing QR…";
        _qrPlaceholder.textAlignment = NSTextAlignmentCenter;
        _qrPlaceholder.frame = CGRectInset(qrFrame, 24 * scale, 24 * scale);
        [_root addSubview:_qrPlaceholder];

        CGFloat textX = CGRectGetMaxX(qrFrame) + 60 * scale;
        CGFloat textWidth = size.width - textX - 112 * scale;
        _instructionsLabel = WGLabel(25 * scale, NO, [UIColor whiteColor]);
        _instructionsLabel.text = @"1. Connect your phone to the same Wi-Fi network.\n\n2. Scan this code with your phone camera and open the pairing page.\n\n3. Upload your WireGuard configuration from the phone.";
        _instructionsLabel.frame = CGRectMake(textX, 185 * scale, textWidth, 300 * scale);
        [_root addSubview:_instructionsLabel];

        _hintLabel = WGLabel(20 * scale, NO, [UIColor colorWithWhite:0.72 alpha:1]);
        _hintLabel.text = @"Keep this screen open while the portal is running.";
        _hintLabel.frame = CGRectMake(textX, 500 * scale, textWidth, 32 * scale);
        [_root addSubview:_hintLabel];

        _statusLabel = WGLabel(19 * scale, YES, [UIColor colorWithRed:1 green:0.43 blue:0.46 alpha:1]);
        _statusLabel.text = @"Loading pairing QR…";
        _statusLabel.frame = CGRectMake(textX, 548 * scale, textWidth, 58 * scale);
        [_root addSubview:_statusLabel];

        _remoteHintLabel = WGLabel(18 * scale, NO, [UIColor colorWithWhite:0.62 alpha:1]);
        _remoteHintLabel.text = @"Press an arrow or Select to refresh or retry.";
        _remoteHintLabel.frame = CGRectMake(112 * scale, 640 * scale, size.width - 224 * scale, 30 * scale);
        [_root addSubview:_remoteHintLabel];

        _statsLabel = WGLabel(27 * scale, NO, [UIColor whiteColor]);
        _statsLabel.frame = CGRectMake(114 * scale, 220 * scale, size.width - 228 * scale, 230 * scale);
        _statsLabel.hidden = YES;
        [_root addSubview:_statsLabel];

        _stopButton = [UIButton buttonWithType:UIButtonTypeCustom];
        _stopButton.frame = CGRectMake(114 * scale, 455 * scale, 300 * scale, 58 * scale);
        _stopButton.layer.cornerRadius = 8 * scale;
        [_stopButton setTitle:@"Stop tunnel" forState:UIControlStateNormal];
        _stopButton.titleLabel.font = WGFont(22 * scale, YES);
        [_stopButton addTarget:self action:@selector(stopTunnel)
              forControlEvents:UIControlEventTouchUpInside];
        _stopButton.hidden = YES;
        [_root addSubview:_stopButton];
        _restartButton = [UIButton buttonWithType:UIButtonTypeCustom];
        _restartButton.frame = CGRectMake(450 * scale, 455 * scale, 300 * scale, 58 * scale);
        _restartButton.layer.cornerRadius = 8 * scale;
        [_restartButton setTitle:@"Restart connection" forState:UIControlStateNormal];
        _restartButton.titleLabel.font = WGFont(22 * scale, YES);
        [_restartButton addTarget:self action:@selector(restartTunnel)
                 forControlEvents:UIControlEventTouchUpInside];
        _restartButton.hidden = YES;
        [_root addSubview:_restartButton];
        _startButton = [UIButton buttonWithType:UIButtonTypeCustom];
        _startButton.frame = _stopButton.frame;
        _startButton.layer.cornerRadius = 8 * scale;
        [_startButton setTitle:@"Start tunnel" forState:UIControlStateNormal];
        _startButton.titleLabel.font = WGFont(22 * scale, YES);
        [_startButton addTarget:self action:@selector(startTunnel)
               forControlEvents:UIControlEventTouchUpInside];
        _startButton.hidden = YES;
        [_root addSubview:_startButton];

        _deleteButton = [UIButton buttonWithType:UIButtonTypeCustom];
        _deleteButton.frame = CGRectMake(450 * scale, 470 * scale, 300 * scale, 62 * scale);
        _deleteButton.layer.cornerRadius = 8 * scale;
        [_deleteButton setTitle:@"Delete configuration" forState:UIControlStateNormal];
        _deleteButton.titleLabel.font = WGFont(22 * scale, YES);
        [_deleteButton addTarget:self action:@selector(deleteConfiguration)
                forControlEvents:UIControlEventTouchUpInside];
        _deleteButton.hidden = YES;
        [_root addSubview:_deleteButton];
        _routerButton = [UIButton buttonWithType:UIButtonTypeCustom];
        _routerButton.frame = CGRectMake(450 * scale, 520 * scale, 300 * scale, 58 * scale);
        _routerButton.layer.cornerRadius = 8 * scale;
        _routerButton.titleLabel.font = WGFont(20 * scale, YES);
        [_routerButton addTarget:self action:@selector(toggleRouterMode)
                forControlEvents:UIControlEventTouchUpInside];
        _routerButton.hidden = YES;
        [_root addSubview:_routerButton];
        _deleteButton.frame = CGRectMake(114 * scale, 520 * scale, 300 * scale, 58 * scale);
        _dhcpButton = [UIButton buttonWithType:UIButtonTypeCustom];
        _dhcpButton.frame = CGRectMake(114 * scale, 585 * scale, 636 * scale, 50 * scale);
        _dhcpButton.layer.cornerRadius = 8 * scale;
        _dhcpButton.titleLabel.font = WGFont(19 * scale, YES);
        [_dhcpButton addTarget:self action:@selector(toggleDHCPMode)
              forControlEvents:UIControlEventTouchUpInside];
        _dhcpButton.hidden = YES;
        [_root addSubview:_dhcpButton];
        _remoteHintLabel.frame = CGRectMake(112 * scale, 645 * scale, size.width - 224 * scale, 28 * scale);

        _messageOverlay = [[UIView alloc] initWithFrame:_root.bounds];
        _messageOverlay.backgroundColor = [UIColor colorWithWhite:0 alpha:0.78];
        _messageOverlay.hidden = YES;
        UIView *messageCard = [[UIView alloc] initWithFrame:CGRectMake(
            150 * scale, 190 * scale, size.width - 300 * scale, 340 * scale)];
        messageCard.backgroundColor = [UIColor colorWithRed:0.20 green:0.035 blue:0.055 alpha:1];
        messageCard.layer.cornerRadius = 14 * scale;
        [_messageOverlay addSubview:messageCard];
        _messageTitle = WGLabel(28 * scale, YES, [UIColor whiteColor]);
        _messageTitle.frame = CGRectMake(32 * scale, 24 * scale,
            messageCard.bounds.size.width - 64 * scale, 44 * scale);
        _messageTitle.textAlignment = NSTextAlignmentCenter;
        [messageCard addSubview:_messageTitle];
        _messageBody = WGLabel(21 * scale, NO, [UIColor colorWithWhite:0.92 alpha:1]);
        _messageBody.frame = CGRectMake(38 * scale, 82 * scale,
            messageCard.bounds.size.width - 76 * scale, 165 * scale);
        _messageBody.textAlignment = NSTextAlignmentCenter;
        [messageCard addSubview:_messageBody];
        UIButton *messageOK = [UIButton buttonWithType:UIButtonTypeCustom];
        messageOK.frame = CGRectMake(250 * scale, 270 * scale,
            messageCard.bounds.size.width - 500 * scale, 52 * scale);
        messageOK.layer.cornerRadius = 8 * scale;
        messageOK.backgroundColor = [UIColor colorWithRed:0.91 green:0.22 blue:0.27 alpha:1];
        [messageOK setTitle:@"OK" forState:UIControlStateNormal];
        messageOK.titleLabel.font = WGFont(22 * scale, YES);
        [messageOK addTarget:self action:@selector(dismissMessage)
            forControlEvents:UIControlEventTouchUpInside];
        [messageCard addSubview:messageOK];
        [_root addSubview:_messageOverlay];
        [self showCheckingPage];
        [self updateInformationActionSelection];
    }
    return self;
}

- (void)layoutSubcontrols {
    [super layoutSubcontrols];
    CGSize size = WGScreenSize();
    [CATransaction begin];
    [CATransaction setDisableActions:YES];
    _host.frame = CGRectMake(0, 0, size.width, size.height);
    _root.frame = _host.bounds;
    [CATransaction commit];

    CALayer *parent = _host.superlayer;
    BOOL flipped = NO;
    for (CALayer *layer = parent; layer; layer = layer.superlayer)
        if (layer.geometryFlipped) flipped = !flipped;
    _host.geometryFlipped = flipped;
}

- (void)didMoveToWindow {
    [super didMoveToWindow];
    [self layoutSubcontrols];
}

- (void)wasPushed {
    [super wasPushed];
    [self startStatusPolling];
}

- (void)wasExhumed {
    [super wasExhumed];
    [self startStatusPolling];
}

- (void)wasPopped {
    ++_requestGeneration;
    [_request cancel];
    _request = nil;
    [_statusRequest cancel];
    _statusRequest = nil;
    [_pollTimer invalidate];
    _pollTimer = nil;
    [NSObject cancelPreviousPerformRequestsWithTarget:self];
    [super wasPopped];
}

- (BOOL)brEventAction:(BREvent *)event {
    int action = [event remoteAction];
    if ([event value] == 1 && action == WGRemoteMenu) {
        BRControllerStack *stack = [[WGBR(BRApplicationStackManager) singleton] stack];
        NSArray *controllers = [stack controllers];
        NSUInteger index = [controllers indexOfObject:self];
        while (index != NSNotFound && index > 0) {
            id controller = controllers[--index];
            NSString *name = NSStringFromClass([controller class]);
            if (![name hasPrefix:@"BL"] &&
                ![controller isKindOfClass:[WGPairController class]] &&
                ![controller isKindOfClass:[WGPairPlaceholder class]]) {
                [stack popToController:controller];
                return YES;
            }
        }
        [stack popController];
        return YES;
    }
    if (_messageVisible && [event value] == 1) {
        if (action == WGRemoteSelect) [self dismissMessage];
        return YES;
    }
    if ([event value] == 1 && _informationPage && action == WGRemoteSelect) {
        if ([_portalState isEqualToString:@"stopped"]) {
            if (_selectedInfoAction == 0) [self startTunnel];
            else [self deleteConfiguration];
        } else if (_selectedInfoAction == 0) [self stopTunnel];
        else if (_selectedInfoAction == 1) [self restartTunnel];
        else if (_selectedInfoAction == 2) [self deleteConfiguration];
        else if (_selectedInfoAction == 3) [self toggleRouterMode];
        else [self toggleDHCPMode];
        return YES;
    }
    if ([event value] == 1 && _informationPage &&
        (action == WGRemoteLeft || action == WGRemoteRight ||
         action == WGRemoteUp || action == WGRemoteDown)) {
        NSUInteger actionCount = [_portalState isEqualToString:@"stopped"] ? 2 :
            (_routerModeEnabled ? 5 : 4);
        if (action == WGRemoteLeft || action == WGRemoteUp)
            _selectedInfoAction = (_selectedInfoAction + actionCount - 1) % actionCount;
        else
            _selectedInfoAction = (_selectedInfoAction + 1) % actionCount;
        [self updateInformationActionSelection];
        return YES;
    }
    if ([event value] == 1 && !_initialStatusLoaded) return YES;
    if ([event value] == 1 && !_informationPage &&
        (action == WGRemoteSelect || action == WGRemoteLeft || action == WGRemoteRight ||
         action == WGRemoteUp || action == WGRemoteDown)) {
        [self refreshPairingQR];
        return YES;
    }
    return [super brEventAction:event];
}

- (void)startStatusPolling {
    if (!_pollTimer)
        _pollTimer = [NSTimer scheduledTimerWithTimeInterval:2.0 target:self
            selector:@selector(refreshStatus) userInfo:nil repeats:YES];
    [self refreshStatus];
}

- (void)refreshStatus {
    if (_statusRequest) return;
    NSURL *url = [NSURL URLWithString:@"http://127.0.0.1:8766/state"];
    NSMutableURLRequest *request = [NSMutableURLRequest requestWithURL:url
        cachePolicy:NSURLRequestReloadIgnoringLocalCacheData timeoutInterval:5.0];
    __weak WGPairController *weakSelf = self;
    _statusRequest = [[NSURLSession sharedSession] dataTaskWithRequest:request
        completionHandler:^(NSData *data, NSURLResponse *response, NSError *error) {
            NSDictionary *result = nil;
            if (!error && [(NSHTTPURLResponse *)response statusCode] == 200)
                result = [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
            dispatch_async(dispatch_get_main_queue(), ^{
                WGPairController *strongSelf = weakSelf;
                if (!strongSelf) return;
                strongSelf->_statusRequest = nil;
                if (![result isKindOfClass:[NSDictionary class]]) {
                    [strongSelf startPortalIfNeeded];
                    return;
                }
                strongSelf->_initialStatusLoaded = YES;
                strongSelf->_portalState = [result objectForKey:@"status"];
                strongSelf->_routerModeEnabled = [[result objectForKey:@"router_enabled"] boolValue];
                strongSelf->_dhcpModeEnabled = [[result objectForKey:@"dhcp_enabled"] boolValue];
                strongSelf->_dhcpInterface = [result objectForKey:@"dhcp_interface"];
                strongSelf->_dhcpError = [result objectForKey:@"dhcp_error"];
                if (!strongSelf->_routerModeEnabled && strongSelf->_selectedInfoAction == 4)
                    strongSelf->_selectedInfoAction = 3;
                strongSelf->_portalLaunchAttempted = NO;
                NSString *state = [result objectForKey:@"status"];
                if ([state isEqualToString:@"connected"]) {
                    [strongSelf showInformationPageWithPeers:[result objectForKey:@"peers"]
                        statsError:[result objectForKey:@"error"]];
                } else if ([state isEqualToString:@"stopped"]) {
                    [strongSelf showInformationPageWithPeers:nil statsError:nil];
                } else if ([state isEqualToString:@"failed"]) {
                    [strongSelf showPortalPage];
                    NSString *message = [result objectForKey:@"error"];
                    if (![message isKindOfClass:[NSString class]] || message.length == 0)
                        message = @"WireGuard did not complete a handshake within 30 seconds.";
                    strongSelf->_statusLabel.text = message;
                    if (!strongSelf->_qrImage.image && !strongSelf->_request)
                        [strongSelf refreshPairingQR];
                    if (!strongSelf->_failurePresented) {
                        strongSelf->_failurePresented = YES;
                        [strongSelf showMessageWithTitle:@"Connection failed" message:message];
                    }
                } else if ([state isEqualToString:@"connecting"] ||
                           [state isEqualToString:@"saved"]) {
                    strongSelf->_failurePresented = NO;
                    [strongSelf showConnectingPage];
                    strongSelf->_statusLabel.text = [strongSelf portalStatusText];
                } else {
                    strongSelf->_failurePresented = NO;
                    [strongSelf showPortalPage];
                    strongSelf->_statusLabel.text = [strongSelf portalStatusText];
                    if (!strongSelf->_qrImage.image && !strongSelf->_request)
                        [strongSelf refreshPairingQR];
                }
            });
        }];
    [_statusRequest resume];
}

- (void)startPortalIfNeeded {
    if (_portalLaunchAttempted) return;
    _portalLaunchAttempted = YES;
    pid_t pid;
    const char *path = "/usr/local/bin/wg-config-portal-launcher";
    char *const arguments[] = {(char *)path, NULL};
    int error = posix_spawn(&pid, path, NULL, NULL, arguments, environ);
    if (error != 0) {
        NSLog(@"[WireGuardPairing] Could not start portal: %s", strerror(error));
        NSString *message = [NSString stringWithFormat:@"Could not start portal: %s", strerror(error)];
        [self showMessageWithTitle:@"Portal unavailable" message:message];
    }
}

- (void)showInformationPageWithPeers:(NSArray *)peers statsError:(NSString *)statsError {
    if (![peers isKindOfClass:[NSArray class]]) peers = @[];
    _informationPage = YES;
    _titleLabel.text = @"WireGuard connection";
    _subtitleLabel.text = @"Verified peer connection";
    _qrImage.hidden = YES;
    _qrPlaceholder.hidden = YES;
    _instructionsLabel.hidden = YES;
    _hintLabel.hidden = YES;
    _statusLabel.hidden = YES;
    _statsLabel.hidden = NO;
    _remoteHintLabel.hidden = NO;
    _remoteHintLabel.text = @"Arrows: choose action. Select: activate.";
    _stopButton.hidden = [_portalState isEqualToString:@"stopped"];
    _restartButton.hidden = [_portalState isEqualToString:@"stopped"];
    _startButton.hidden = ![_portalState isEqualToString:@"stopped"];
    _deleteButton.hidden = NO;
    _routerButton.hidden = [_portalState isEqualToString:@"stopped"];
    _dhcpButton.hidden = [_portalState isEqualToString:@"stopped"] || !_routerModeEnabled;
    if ([_portalState isEqualToString:@"stopped"]) {
        _subtitleLabel.text = @"Saved configuration; tunnel stopped";
        _statsLabel.text = @"Tunnel stopped.\nConfiguration remains saved.";
        _remoteHintLabel.text = @"Arrows: choose action. Select: activate. Menu: leave.";
        _selectedInfoAction = 0;
        [self updateInformationActionSelection];
        return;
    }
    [self updateInformationActionSelection];
    if ([statsError isKindOfClass:[NSString class]] && statsError.length > 0) {
        _statsLabel.text = [@"Peer statistics unavailable: " stringByAppendingString:statsError];
        if (_dhcpError.length > 0)
            _statsLabel.text = [_statsLabel.text stringByAppendingFormat:@"\nDHCP server: %@", _dhcpError];
        return;
    }
    unsigned long long received = 0;
    unsigned long long sent = 0;
    NSUInteger count = 0;
    NSMutableString *details = [NSMutableString string];
    for (id item in peers) {
        if (![item isKindOfClass:[NSDictionary class]]) continue;
        NSDictionary *peer = item;
        unsigned long long peerReceived = [[peer objectForKey:@"rx_bytes"] unsignedLongLongValue];
        unsigned long long peerSent = [[peer objectForKey:@"tx_bytes"] unsignedLongLongValue];
        received += peerReceived;
        sent += peerSent;
        ++count;
        [details appendFormat:@"\nPeer %lu: down %@ / up %@",
            (unsigned long)count, WGFormatBytes(peerReceived), WGFormatBytes(peerSent)];
    }
    _statsLabel.text = [NSString stringWithFormat:
        @"Peers: %lu\nTotal down: %@\nTotal up: %@%@",
        (unsigned long)count, WGFormatBytes(received), WGFormatBytes(sent), details];
    if (_dhcpError.length > 0)
        _statsLabel.text = [_statsLabel.text stringByAppendingFormat:@"\nDHCP server: %@", _dhcpError];
}

- (void)showCheckingPage {
    _informationPage = NO;
    _titleLabel.text = @"WireGuard TV";
    _subtitleLabel.text = @"Checking saved configuration…";
    _qrImage.hidden = YES;
    _qrPlaceholder.hidden = YES;
    _instructionsLabel.hidden = YES;
    _hintLabel.hidden = YES;
    _statusLabel.hidden = NO;
    _statusLabel.text = @"Checking saved configuration…";
    _statsLabel.hidden = YES;
    _remoteHintLabel.hidden = YES;
    _stopButton.hidden = YES;
    _restartButton.hidden = YES;
    _startButton.hidden = YES;
    _deleteButton.hidden = YES;
    _routerButton.hidden = YES;
    _dhcpButton.hidden = YES;
}

- (void)showConnectingPage {
    _informationPage = NO;
    _titleLabel.text = @"Starting WireGuard";
    _subtitleLabel.text = @"Saved configuration found";
    _qrImage.hidden = YES;
    _qrPlaceholder.hidden = YES;
    _instructionsLabel.hidden = YES;
    _hintLabel.hidden = YES;
    _statusLabel.hidden = NO;
    _statusLabel.text = @"Waiting for verified WireGuard handshake…";
    _statsLabel.hidden = YES;
    _remoteHintLabel.hidden = YES;
    _stopButton.hidden = YES;
    _restartButton.hidden = YES;
    _startButton.hidden = YES;
    _deleteButton.hidden = YES;
    _routerButton.hidden = YES;
    _dhcpButton.hidden = YES;
}

- (void)showPortalPage {
    _informationPage = NO;
    _titleLabel.text = @"WireGuard setup";
    _subtitleLabel.text = @"Pair this Apple TV with the phone upload portal";
    _qrImage.hidden = NO;
    _qrPlaceholder.hidden = _qrImage.image != nil;
    _instructionsLabel.hidden = NO;
    _hintLabel.hidden = NO;
    _statusLabel.hidden = NO;
    _statsLabel.hidden = YES;
    _remoteHintLabel.hidden = NO;
    _remoteHintLabel.text = @"Press an arrow or Select to refresh or retry.";
    _stopButton.hidden = YES;
    _restartButton.hidden = YES;
    _startButton.hidden = YES;
    _deleteButton.hidden = YES;
    _routerButton.hidden = YES;
    _dhcpButton.hidden = YES;
}

- (void)updateInformationActionSelection {
    UIColor *normal = [UIColor colorWithRed:0.28 green:0.09 blue:0.12 alpha:1];
    UIColor *selectedStop = [UIColor colorWithRed:0.91 green:0.22 blue:0.27 alpha:1];
    UIColor *selectedDelete = [UIColor colorWithRed:1 green:0.45 blue:0.48 alpha:1];
    UIColor *selectedRouter = [UIColor colorWithRed:0.78 green:0.13 blue:0.20 alpha:1];
    UIColor *darkText = [UIColor colorWithRed:0.12 green:0.025 blue:0.04 alpha:1];
    NSString *routerTitle = _routerModeEnabled ? @"Router mode: On" : @"Router mode: Off";
    NSString *dhcpTitle = _dhcpModeEnabled ? @"DHCP server: On" : @"DHCP server: Off";
    BOOL stopped = [_portalState isEqualToString:@"stopped"];
    NSUInteger deleteAction = stopped ? 1 : 2;
    if (_dhcpError.length > 0) dhcpTitle = @"DHCP server: Error";
    if (!_dhcpModeEnabled && _dhcpInterface.length > 0 && _dhcpError.length == 0)
        dhcpTitle = [NSString stringWithFormat:@"DHCP server: Off (%@)", _dhcpInterface];
    [_routerButton setTitle:routerTitle forState:UIControlStateNormal];
    [_dhcpButton setTitle:dhcpTitle forState:UIControlStateNormal];
    _stopButton.backgroundColor = _selectedInfoAction == 0 ? selectedStop : normal;
    _startButton.backgroundColor = _selectedInfoAction == 0 ? selectedStop : normal;
    _restartButton.backgroundColor = _selectedInfoAction == 1 ? selectedStop : normal;
    _deleteButton.backgroundColor = _selectedInfoAction == deleteAction ? selectedDelete : normal;
    _routerButton.backgroundColor = _selectedInfoAction == 3 ? selectedRouter : normal;
    _dhcpButton.backgroundColor = _selectedInfoAction == 4 ? selectedRouter : normal;
    [_stopButton setTitleColor:_selectedInfoAction == 0 ? darkText : [UIColor whiteColor]
                      forState:UIControlStateNormal];
    [_startButton setTitleColor:_selectedInfoAction == 0 ? darkText : [UIColor whiteColor]
                       forState:UIControlStateNormal];
    [_restartButton setTitleColor:_selectedInfoAction == 1 ? darkText : [UIColor whiteColor]
                         forState:UIControlStateNormal];
    [_deleteButton setTitleColor:_selectedInfoAction == deleteAction ? darkText : [UIColor whiteColor]
                        forState:UIControlStateNormal];
    [_routerButton setTitleColor:_selectedInfoAction == 3 ? darkText : [UIColor whiteColor]
                        forState:UIControlStateNormal];
    [_dhcpButton setTitleColor:_selectedInfoAction == 4 ? darkText : [UIColor whiteColor]
                       forState:UIControlStateNormal];
}

- (NSString *)portalStatusText {
    if ([_portalState isEqualToString:@"unconfigured"])
        return @"Waiting for config…";
    if ([_portalState isEqualToString:@"connecting"] || [_portalState isEqualToString:@"saved"])
        return @"Config uploaded. Waiting for handshake…";
    if ([_portalState isEqualToString:@"failed"] && _statusLabel.text.length > 0)
        return _statusLabel.text;
    return @"Pairing QR ready.";
}

- (void)deleteConfiguration {
    if (!_informationPage || _statusRequest) return;
    NSURL *url = [NSURL URLWithString:@"http://127.0.0.1:8766/config"];
    NSMutableURLRequest *request = [NSMutableURLRequest requestWithURL:url
        cachePolicy:NSURLRequestReloadIgnoringLocalCacheData timeoutInterval:10.0];
    request.HTTPMethod = @"DELETE";
    __weak WGPairController *weakSelf = self;
    _statusRequest = [[NSURLSession sharedSession] dataTaskWithRequest:request
        completionHandler:^(NSData *data, NSURLResponse *response, NSError *error) {
            dispatch_async(dispatch_get_main_queue(), ^{
                WGPairController *strongSelf = weakSelf;
                if (!strongSelf) return;
                strongSelf->_statusRequest = nil;
                if (error || [(NSHTTPURLResponse *)response statusCode] != 204) {
                    [strongSelf showMessageWithTitle:@"Could not delete configuration"
                        message:@"The saved configuration could not be removed. Try again."];
                    return;
                }
                strongSelf->_failurePresented = NO;
                strongSelf->_portalState = @"unconfigured";
                strongSelf->_routerModeEnabled = NO;
                [strongSelf showPortalPage];
                strongSelf->_statusLabel.text = [strongSelf portalStatusText];
                [strongSelf refreshPairingQR];
            });
        }];
    [_statusRequest resume];
}

- (void)toggleRouterMode {
    if (!_informationPage || _statusRequest || [_portalState isEqualToString:@"stopped"]) return;
    NSURL *url = [NSURL URLWithString:@"http://127.0.0.1:8766/router"];
    NSMutableURLRequest *request = [NSMutableURLRequest requestWithURL:url
        cachePolicy:NSURLRequestReloadIgnoringLocalCacheData timeoutInterval:10.0];
    request.HTTPMethod = @"POST";
    request.HTTPBody = [NSJSONSerialization dataWithJSONObject:
        @{@"enabled": @(!_routerModeEnabled)} options:0 error:nil];
    [request setValue:@"application/json" forHTTPHeaderField:@"Content-Type"];
    __weak WGPairController *weakSelf = self;
    _statusRequest = [[NSURLSession sharedSession] dataTaskWithRequest:request
        completionHandler:^(NSData *data, NSURLResponse *response, NSError *error) {
            NSDictionary *result = nil;
            if (!error && [(NSHTTPURLResponse *)response statusCode] == 200)
                result = [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
            dispatch_async(dispatch_get_main_queue(), ^{
                WGPairController *strongSelf = weakSelf;
                if (!strongSelf) return;
                strongSelf->_statusRequest = nil;
                if (error || ![result isKindOfClass:[NSDictionary class]] ||
                    ![result objectForKey:@"router_enabled"]) {
                    NSString *message = error.localizedDescription;
                    if ([data length] > 0) {
                        NSString *serverMessage = [[NSString alloc] initWithData:data
                            encoding:NSUTF8StringEncoding];
                        if (serverMessage.length > 0)
                            message = [serverMessage stringByTrimmingCharactersInSet:
                                [NSCharacterSet whitespaceAndNewlineCharacterSet]];
                    }
                    if (message.length == 0)
                        message = @"Router mode could not be changed. Try again.";
                    [strongSelf showMessageWithTitle:@"Router mode unavailable" message:message];
                    return;
                }
                strongSelf->_routerModeEnabled =
                    [[result objectForKey:@"router_enabled"] boolValue];
                if (!strongSelf->_routerModeEnabled) {
                    strongSelf->_dhcpModeEnabled = NO;
                    strongSelf->_dhcpError = nil;
                    if (strongSelf->_selectedInfoAction == 4)
                        strongSelf->_selectedInfoAction = 3;
                }
                [strongSelf updateInformationActionSelection];
            });
        }];
    [_statusRequest resume];
}

- (void)toggleDHCPMode {
    if (!_informationPage || _statusRequest || !_routerModeEnabled ||
        [_portalState isEqualToString:@"stopped"]) return;
    NSURL *url = [NSURL URLWithString:@"http://127.0.0.1:8766/dhcp"];
    NSMutableURLRequest *request = [NSMutableURLRequest requestWithURL:url
        cachePolicy:NSURLRequestReloadIgnoringLocalCacheData timeoutInterval:10.0];
    request.HTTPMethod = @"POST";
    request.HTTPBody = [NSJSONSerialization dataWithJSONObject:
        @{@"enabled": @(!_dhcpModeEnabled)} options:0 error:nil];
    [request setValue:@"application/json" forHTTPHeaderField:@"Content-Type"];
    __weak WGPairController *weakSelf = self;
    _statusRequest = [[NSURLSession sharedSession] dataTaskWithRequest:request
        completionHandler:^(NSData *data, NSURLResponse *response, NSError *error) {
            NSDictionary *result = nil;
            if (!error && [(NSHTTPURLResponse *)response statusCode] == 200)
                result = [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
            dispatch_async(dispatch_get_main_queue(), ^{
                WGPairController *strongSelf = weakSelf;
                if (!strongSelf) return;
                strongSelf->_statusRequest = nil;
                if (error || ![result isKindOfClass:[NSDictionary class]] ||
                    ![result objectForKey:@"dhcp_enabled"]) {
                    NSString *message = error.localizedDescription;
                    if ([data length] > 0) {
                        NSString *serverMessage = [[NSString alloc] initWithData:data
                            encoding:NSUTF8StringEncoding];
                        if (serverMessage.length > 0)
                            message = [serverMessage stringByTrimmingCharactersInSet:
                                [NSCharacterSet whitespaceAndNewlineCharacterSet]];
                    }
                    if (message.length == 0)
                        message = @"Check Ethernet interface setup and dnsmasq installation.";
                    [strongSelf showMessageWithTitle:@"DHCP server unavailable" message:message];
                    return;
                }
                strongSelf->_dhcpModeEnabled =
                    [[result objectForKey:@"dhcp_enabled"] boolValue];
                strongSelf->_dhcpError = nil;
                [strongSelf updateInformationActionSelection];
            });
        }];
    [_statusRequest resume];
}

- (void)startTunnel {
    if (!_informationPage || _statusRequest || ![_portalState isEqualToString:@"stopped"]) return;
    NSURL *url = [NSURL URLWithString:@"http://127.0.0.1:8766/tunnel/start"];
    NSMutableURLRequest *request = [NSMutableURLRequest requestWithURL:url
        cachePolicy:NSURLRequestReloadIgnoringLocalCacheData timeoutInterval:10.0];
    request.HTTPMethod = @"POST";
    __weak WGPairController *weakSelf = self;
    _statusRequest = [[NSURLSession sharedSession] dataTaskWithRequest:request
        completionHandler:^(NSData *data, NSURLResponse *response, NSError *error) {
            dispatch_async(dispatch_get_main_queue(), ^{
                WGPairController *strongSelf = weakSelf;
                if (!strongSelf) return;
                strongSelf->_statusRequest = nil;
                if (error || [(NSHTTPURLResponse *)response statusCode] != 202) {
                    NSString *message = error.localizedDescription;
                    if ([data length] > 0) {
                        NSString *serverMessage = [[NSString alloc] initWithData:data
                            encoding:NSUTF8StringEncoding];
                        if (serverMessage.length > 0)
                            message = [serverMessage stringByTrimmingCharactersInSet:
                                [NSCharacterSet whitespaceAndNewlineCharacterSet]];
                    }
                    if (message.length == 0)
                        message = @"The saved tunnel could not be started. Try again.";
                    [strongSelf showMessageWithTitle:@"Could not start tunnel" message:message];
                    return;
                }
                strongSelf->_portalState = @"connecting";
                [strongSelf showConnectingPage];
            });
        }];
    [_statusRequest resume];
}

- (void)restartTunnel {
    if (!_informationPage || _statusRequest || [_portalState isEqualToString:@"stopped"]) return;
    NSURL *url = [NSURL URLWithString:@"http://127.0.0.1:8766/tunnel/restart"];
    NSMutableURLRequest *request = [NSMutableURLRequest requestWithURL:url
        cachePolicy:NSURLRequestReloadIgnoringLocalCacheData timeoutInterval:10.0];
    request.HTTPMethod = @"POST";
    __weak WGPairController *weakSelf = self;
    _statusRequest = [[NSURLSession sharedSession] dataTaskWithRequest:request
        completionHandler:^(NSData *data, NSURLResponse *response, NSError *error) {
            dispatch_async(dispatch_get_main_queue(), ^{
                WGPairController *strongSelf = weakSelf;
                if (!strongSelf) return;
                strongSelf->_statusRequest = nil;
                if (error || [(NSHTTPURLResponse *)response statusCode] != 202) {
                    NSString *message = error.localizedDescription;
                    if ([data length] > 0) {
                        NSString *serverMessage = [[NSString alloc] initWithData:data
                            encoding:NSUTF8StringEncoding];
                        if (serverMessage.length > 0)
                            message = [serverMessage stringByTrimmingCharactersInSet:
                                [NSCharacterSet whitespaceAndNewlineCharacterSet]];
                    }
                    if (message.length == 0)
                        message = @"The WireGuard connection could not be restarted. Try again.";
                    [strongSelf showMessageWithTitle:@"Could not restart connection" message:message];
                    return;
                }
                strongSelf->_portalState = @"connecting";
                [strongSelf showConnectingPage];
            });
        }];
    [_statusRequest resume];
}

- (void)stopTunnel {
    if (!_informationPage || _statusRequest || [_portalState isEqualToString:@"stopped"]) return;
    NSURL *url = [NSURL URLWithString:@"http://127.0.0.1:8766/tunnel/stop"];
    NSMutableURLRequest *request = [NSMutableURLRequest requestWithURL:url
        cachePolicy:NSURLRequestReloadIgnoringLocalCacheData timeoutInterval:10.0];
    request.HTTPMethod = @"POST";
    __weak WGPairController *weakSelf = self;
    _statusRequest = [[NSURLSession sharedSession] dataTaskWithRequest:request
        completionHandler:^(NSData *data, NSURLResponse *response, NSError *error) {
            dispatch_async(dispatch_get_main_queue(), ^{
                WGPairController *strongSelf = weakSelf;
                if (!strongSelf) return;
                strongSelf->_statusRequest = nil;
                if (error || [(NSHTTPURLResponse *)response statusCode] != 204) {
                    NSString *message = error.localizedDescription;
                    if ([data length] > 0) {
                        NSString *serverMessage = [[NSString alloc] initWithData:data
                            encoding:NSUTF8StringEncoding];
                        if (serverMessage.length > 0)
                            message = [serverMessage stringByTrimmingCharactersInSet:
                                [NSCharacterSet whitespaceAndNewlineCharacterSet]];
                    }
                    if (message.length == 0) message = @"The tunnel could not be stopped. Try again.";
                    [strongSelf showMessageWithTitle:@"Could not stop tunnel" message:message];
                    return;
                }
                strongSelf->_portalState = @"stopped";
                [strongSelf showInformationPageWithPeers:nil statsError:nil];
            });
        }];
    [_statusRequest resume];
}

- (void)refreshPairingQR {
    ++_requestGeneration;
    NSUInteger generation = _requestGeneration;
    [_request cancel];
    _qrImage.image = nil;
    _qrPlaceholder.hidden = NO;
    _qrPlaceholder.text = @"Loading pairing QR…";
    if (![_portalState isEqualToString:@"failed"])
        _statusLabel.text = @"Contacting the local portal…";

    NSURL *url = [NSURL URLWithString:@"http://127.0.0.1:8766/pairing.png"];
    NSMutableURLRequest *request = [NSMutableURLRequest requestWithURL:url
        cachePolicy:NSURLRequestReloadIgnoringLocalCacheData timeoutInterval:6.0];
    __weak WGPairController *weakSelf = self;
    _request = [[NSURLSession sharedSession] dataTaskWithRequest:request
        completionHandler:^(NSData *data, NSURLResponse *response, NSError *error) {
            UIImage *image = nil;
            if (!error && [(NSHTTPURLResponse *)response statusCode] == 200)
                image = [UIImage imageWithData:data];
            dispatch_async(dispatch_get_main_queue(), ^{
                WGPairController *strongSelf = weakSelf;
                if (!strongSelf || generation != strongSelf->_requestGeneration) return;
                strongSelf->_request = nil;
                if (image) {
                    strongSelf->_qrImage.image = image;
                    strongSelf->_qrPlaceholder.hidden = YES;
                    if (![strongSelf->_portalState isEqualToString:@"failed"])
                        strongSelf->_statusLabel.text = [strongSelf portalStatusText];
                } else {
                    strongSelf->_qrPlaceholder.text = @"Pairing portal unavailable";
                    if (![strongSelf->_portalState isEqualToString:@"failed"])
                        strongSelf->_statusLabel.text =
                            @"Check that the portal is running, then press Select to retry.";
                }
            });
        }];
    [_request resume];
}

- (void)showMessageWithTitle:(NSString *)title message:(NSString *)message {
    _messageTitle.text = title;
    _messageBody.text = message;
    _messageVisible = YES;
    _messageOverlay.hidden = NO;
    [_root bringSubviewToFront:_messageOverlay];
}

- (void)dismissMessage {
    _messageVisible = NO;
    _messageOverlay.hidden = YES;
}

@end

@implementation WGPairPlaceholder
@end

@interface WGPairAppliance : BRBaseAppliance {
    WGPairApplianceInfo *_pairInfo;
    NSArray *_categories;
}
@end

@implementation WGPairAppliance

- (id)init {
    return [self initWithApplianceInfo:nil];
}

- (id)initWithApplianceInfo:(id)info {
    if (!WGReady) return nil;
    if ((self = [super initWithApplianceInfo:info])) {
        _pairInfo = [[WGPairApplianceInfo alloc] init];
        id category = [WGBR(BRApplianceCategory) categoryWithName:@"WireGuard TV"
            identifier:@"wireguard-pairing" preferredOrder:0];
        _categories = category ? @[category] : @[];
    }
    return self;
}

- (id)applianceInfo { return _pairInfo; }
- (id)applianceCategories { return _categories; }
- (id)identifierForContentAlias:(id)alias { return @"wireguard-pairing"; }
- (BOOL)handleObjectSelection:(id)object userInfo:(id)userInfo { return YES; }
- (BOOL)handlePlay:(id)item userInfo:(id)userInfo { return NO; }
- (id)controllerForIdentifier:(id)identifier args:(id)args {
    dispatch_async(dispatch_get_main_queue(), ^{
        BRControllerStack *stack = [[WGBR(BRApplicationStackManager) singleton] stack];
        for (id controller in [stack controllers])
            if ([controller isKindOfClass:[WGPairController class]]) return;
        [stack pushController:[[WGPairController alloc] init]];
    });
    return [[WGPairPlaceholder alloc] init];
}

@end
