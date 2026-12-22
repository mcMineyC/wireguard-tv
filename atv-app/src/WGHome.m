#import "WGHome.h"
#import "WGPortal.h"

static const NSTimeInterval kPollInterval = 2;
static const NSInteger kPollsUntilUnavailable = 5;

@implementation WGHome {
    NSDictionary *_state;           // the last reply of /state; nil until the portal has answered
    NSTimer *_pollTimer;
    NSUInteger _generation;         // a change to the tunnel makes the replies to older polls stale
    NSInteger _failedPolls;
    BOOL _visible, _polling, _acting, _launched, _failureShown;
    UIView *_qrCard;
    UIImageView *_qrImage;
    UILabel *_qrNote;
    BOOL _qrLoading;
}

- (instancetype)init {
    if ((self = [super init])) self.frkTitle = @"WireGuard";
    return self;
}

- (void)dealloc { [_pollTimer invalidate]; }

// ---- layout ----
- (void)frkBuildTile:(UIView *)tile {
    tile.clipsToBounds = YES;
    UIImageView *icon = [[UIImageView alloc] initWithFrame:tile.bounds];
    icon.contentMode = UIViewContentModeScaleAspectFill;
    icon.image = [UIImage imageWithContentsOfFile:[FRKBundle() pathForResource:@"AppIcon" ofType:@"png"]];
    [tile addSubview:icon];
}

- (void)frkBuildSide {
    [super frkBuildSide];
    // The QR code covers the icon tile while pairing. White, with a margin, or phones can't read it.
    CGFloat side = FRKP(380);
    _qrCard = [[UIView alloc] initWithFrame:CGRectMake(FRKP(350) - side / 2, self.frkRoot.bounds.size.height / 2 - side / 2, side, side)];
    _qrCard.backgroundColor = [UIColor whiteColor];
    _qrCard.layer.cornerRadius = FRKP(12);
    _qrCard.hidden = YES;
    _qrImage = [[UIImageView alloc] initWithFrame:CGRectInset(_qrCard.bounds, FRKP(16), FRKP(16))];
    _qrImage.contentMode = UIViewContentModeScaleAspectFit;
    _qrImage.layer.magnificationFilter = kCAFilterNearest;
    [_qrCard addSubview:_qrImage];
    _qrNote = FRKLabel(FRKFont(20), FRKRGB(0x383838), 0);
    _qrNote.textAlignment = NSTextAlignmentCenter;
    _qrNote.frame = _qrImage.frame;
    [_qrCard addSubview:_qrNote];
    [self.frkRoot addSubview:_qrCard];
}

// ---- lifecycle ----
- (void)frkAppear:(BOOL)first {
    _visible = YES;
    [super frkAppear:first];
    if (_wgDemo) { [self wgShowState:_wgDemo]; return; }
    [_pollTimer invalidate];
    _pollTimer = [NSTimer scheduledTimerWithTimeInterval:kPollInterval target:self selector:@selector(wgPoll) userInfo:nil repeats:YES];
    [self wgPoll];
}

- (void)frkDisappear:(BOOL)final {
    _visible = NO;
    [_pollTimer invalidate];
    _pollTimer = nil;
    [super frkDisappear:final];
}

- (BOOL)frkKey:(FRKKey)key repeat:(BOOL)isRepeat {
    if (key != FRKKeyMenu) return [super frkKey:key repeat:isRepeat];
    // Back to the main menu: past the blank placeholder and beigelist's (BL...) screens under this one.
    BRControllerStack *stack = [self stack];
    NSArray *controllers = [stack controllers];
    NSUInteger i = [controllers indexOfObject:self];
    while (i != NSNotFound && i > 0) {
        id c = controllers[--i];
        if ([NSStringFromClass([c class]) hasPrefix:@"BL"] || [c isKindOfClass:[FRKScreen class]]) continue;
        [stack popToController:c];
        return YES;
    }
    return NO;                      // none found: the default, pop this screen
}

// ---- portal state ----
- (NSString *)wgStatus { return FRKString(_state[@"status"]); }
- (BOOL)wgFlag:(NSString *)key { return [FRKString(_state[key]) boolValue]; }

// No tunnel and none on its way: show the pairing code.
- (BOOL)wgPairing {
    return _state && ![@[@"connected", @"stopped", @"connecting", @"saved"] containsObject:[self wgStatus]];
}

- (void)wgPoll {
    if (_polling || _acting || _wgDemo) return;
    _polling = YES;
    NSUInteger generation = _generation;
    __weak WGHome *weak = self;
    [WGPortal request:@"GET" path:@"/state" body:nil timeout:5 done:^(NSData *data, NSInteger status, NSString *message) {
        WGHome *me = weak;
        if (!me) return;
        me->_polling = NO;
        if (generation != me->_generation || !me->_visible) return;
        id json = status == 200 ? [NSJSONSerialization JSONObjectWithData:data options:0 error:NULL] : nil;
        if ([json isKindOfClass:[NSDictionary class]]) [me wgShowState:json];
        else [me wgPollFailed];
    }];
}

- (void)wgPollFailed {
    if (++_failedPolls == kPollsUntilUnavailable) {
        _state = nil;
        _qrImage.image = nil;       // a restarted portal has a new pairing token
        [self frkReload];
    }
    if (_launched) return;
    _launched = YES;
    NSString *error = [WGPortal launch];
    if (error) [self wgAlert:@"Portal Unavailable" message:error];
}

- (void)wgShowState:(NSDictionary *)state {
    _failedPolls = 0;
    _launched = NO;
    BOOL changed = ![state isEqual:_state];
    _state = [state copy];
    if (changed) [self frkReload];
    if ([self wgPairing] && !_qrImage.image) [self wgLoadQR];
    if (![[self wgStatus] isEqualToString:@"failed"]) { _failureShown = NO; return; }
    if (_failureShown) return;
    _failureShown = YES;
    [self wgShowFailure];
}

- (void)wgShowFailure {
    NSString *error = FRKString(_state[@"error"]);
    [self wgAlert:@"Connection Failed" message:error.length ? error : @"WireGuard did not complete a handshake within 30 seconds."];
}

- (void)wgLoadQR {
    if (_qrLoading || _wgDemo) return;
    _qrLoading = YES;
    _qrImage.image = nil;
    _qrNote.text = @"Loading the pairing code…";
    __weak WGHome *weak = self;
    [WGPortal request:@"GET" path:@"/pairing.png" body:nil timeout:6 done:^(NSData *data, NSInteger status, NSString *message) {
        WGHome *me = weak;
        if (!me) return;
        me->_qrLoading = NO;
        me->_qrImage.image = status == 200 ? [UIImage imageWithData:data] : nil;
        me->_qrNote.text = me->_qrImage.image ? nil : @"The pairing code is unavailable. Trying again…";
    }];
}

// ---- actions ----
- (void)wgAlert:(NSString *)title message:(NSString *)message {
    if ([self frkAlive]) [self frkPush:[FRKDialog alertWithTitle:title message:message]];
}

// Sends one change to the portal. `expected` is the status of success; anything else shows an alert.
- (void)wgSend:(NSString *)method path:(NSString *)path body:(id)body expect:(NSInteger)expected
     failTitle:(NSString *)title fallback:(NSString *)fallback then:(NSDictionary *)changes {
    if (_acting || _wgDemo) return;
    _acting = YES;
    ++_generation;
    [self frkBusy:YES];
    __weak WGHome *weak = self;
    [WGPortal request:method path:path body:body timeout:10 done:^(NSData *data, NSInteger status, NSString *message) {
        WGHome *me = weak;
        if (!me) return;
        me->_acting = NO;
        [me frkBusy:NO];
        if (status != expected) {
            [me wgAlert:title message:message.length ? message : fallback];
            return;
        }
        // Show the result now; the next poll brings the full state.
        NSMutableDictionary *state = [NSMutableDictionary dictionaryWithDictionary:me->_state];
        [state addEntriesFromDictionary:changes];
        me->_state = state;
        [me frkReload];
        if (me->_visible) [me wgPoll];
    }];
}

- (void)wgStart {
    [self wgSend:@"POST" path:@"/tunnel/start" body:nil expect:202 failTitle:@"Could Not Start Tunnel"
        fallback:@"The saved tunnel could not be started. Try again." then:@{@"status": @"connecting"}];
}

- (void)wgStop {
    [self wgSend:@"POST" path:@"/tunnel/stop" body:nil expect:204 failTitle:@"Could Not Stop Tunnel"
        fallback:@"The tunnel could not be stopped. Try again." then:@{@"status": @"stopped"}];
}

- (void)wgRestart {
    [self wgSend:@"POST" path:@"/tunnel/restart" body:nil expect:202 failTitle:@"Could Not Restart Connection"
        fallback:@"The WireGuard connection could not be restarted. Try again." then:@{@"status": @"connecting"}];
}

- (void)wgToggleRouter {
    BOOL on = ![self wgFlag:@"router_enabled"];
    NSDictionary *changes = on ? @{@"router_enabled": @YES} : @{@"router_enabled": @NO, @"dhcp_enabled": @NO, @"dhcp_error": @""};
    [self wgSend:@"POST" path:@"/router" body:@{@"enabled": @(on)} expect:200 failTitle:@"Router Mode Unavailable"
        fallback:@"Router mode could not be changed. Try again." then:changes];
    // The DHCP server starts with router mode; the next poll shows it.
}

- (void)wgToggleDHCP {
    BOOL on = ![self wgFlag:@"dhcp_enabled"];
    [self wgSend:@"POST" path:@"/dhcp" body:@{@"enabled": @(on)} expect:200 failTitle:@"DHCP Server Unavailable"
        fallback:@"The DHCP server could not be changed. Try again." then:@{@"dhcp_enabled": @(on), @"dhcp_error": @""}];
}

- (void)wgConfirmDelete {
    __weak WGHome *weak = self;
    [self frkPush:[FRKDialog confirmWithTitle:@"Delete Configuration?"
                                      message:@"This stops the tunnel and removes the saved configuration. To connect again, upload it from your phone."
                                 confirmTitle:@"Delete" destructive:YES handler:^(BOOL confirmed) {
        if (!confirmed) return;
        [weak wgSend:@"DELETE" path:@"/config" body:nil expect:204 failTitle:@"Could Not Delete Configuration"
            fallback:@"The saved configuration could not be removed. Try again."
                then:@{@"status": @"unconfigured", @"router_enabled": @NO, @"dhcp_enabled": @NO}];
    }]];
}

// ---- rows ----
static FRKListItem *WGInfo(NSString *title, NSString *value) {
    FRKListItem *i = [FRKListItem key:[@"info:" stringByAppendingString:title] title:title value:value action:nil];
    i.inert = YES;
    return i;
}

- (NSArray *)frkItems {
    __weak WGHome *weak = self;
    NSString *status = [self wgStatus];
    BOOL pairing = [self wgPairing];
    _qrCard.hidden = !pairing;

    if (!_state) {
        if (_failedPolls < kPollsUntilUnavailable) return @[[FRKListItem note:@"Checking the saved configuration…"]];
        return @[[FRKListItem note:@"The WireGuard portal is not running."],
                 [FRKListItem key:@"retry" title:@"Try Again" value:nil action:^{
                     WGHome *me = weak;
                     if (!me) return;
                     me->_launched = NO;
                     me->_failedPolls = 0;
                     [me wgPoll];
                 }]];
    }
    if (pairing) {
        NSMutableArray *rows = [NSMutableArray arrayWithObject:[FRKListItem header:@"Set Up With Your Phone" value:nil]];
        for (NSString *step in @[@"1. Join the same Wi-Fi network", @"2. Scan the code with the camera", @"3. Upload your WireGuard config"])
            [rows addObject:[FRKListItem note:step]];
        [rows addObject:[FRKListItem header:@"Pairing" value:nil]];
        if ([status isEqualToString:@"failed"])
            [rows addObject:[[FRKListItem key:@"failure" title:@"Last Attempt" value:@"Failed" action:^{ [weak wgShowFailure]; }] withChevron]];
        [rows addObject:[FRKListItem key:@"reload" title:@"Reload Code" value:nil action:^{ [weak wgLoadQR]; }]];
        return rows;
    }

    FRKListItem *delete = [[FRKListItem key:@"delete" title:@"Delete Configuration" value:nil action:^{ [weak wgConfirmDelete]; }] withChevron];
    // Start and Stop share a key, so the focus stays on the row when one replaces the other.
    BOOL router = [self wgFlag:@"router_enabled"];
    FRKListItem *routerRow = [FRKListItem key:@"router" title:@"Router Mode" value:router ? @"On" : @"Off" action:^{ [weak wgToggleRouter]; }];
    NSString *lastError = FRKString(_state[@"error"]);
    FRKListItem *errorRow = lastError.length ? [[FRKListItem key:@"lasterror" title:@"Last Attempt" value:@"Failed"
        action:^{ [weak wgAlert:@"Connection Failed" message:lastError]; }] withChevron] : nil;
    if ([status isEqualToString:@"stopped"]) {
        NSMutableArray *rows = [NSMutableArray arrayWithObjects:
            [FRKListItem header:@"Tunnel" value:@"Stopped"],
            [FRKListItem key:@"tunnel" title:@"Start Tunnel" value:nil action:^{ [weak wgStart]; }], nil];
        if (errorRow) [rows addObject:errorRow];
        [rows addObjectsFromArray:@[[FRKListItem header:@"Router" value:nil], routerRow,
                                    [FRKListItem header:@"Configuration" value:nil], delete]];
        return rows;
    }
    if (![status isEqualToString:@"connected"]) {
        NSMutableArray *rows = [NSMutableArray arrayWithObjects:
            [FRKListItem header:@"Tunnel" value:@"Connecting"], [FRKListItem note:@"Waiting for the handshake…"], nil];
        // Router mode tries until it works, so it needs a way out.
        if (router) [rows addObject:[FRKListItem key:@"tunnel" title:@"Stop Tunnel" value:nil action:^{ [weak wgStop]; }]];
        if (errorRow) [rows addObject:errorRow];
        return rows;
    }

    NSMutableArray *rows = [NSMutableArray arrayWithObjects:
        [FRKListItem header:@"Tunnel" value:@"Connected"],
        [FRKListItem key:@"tunnel" title:@"Stop Tunnel" value:nil action:^{ [weak wgStop]; }],
        [FRKListItem key:@"restart" title:@"Restart Connection" value:nil action:^{ [weak wgRestart]; }], nil];

    [rows addObject:[FRKListItem header:@"Router" value:nil]];
    [rows addObject:routerRow];
    NSString *dhcpError = FRKString(_state[@"dhcp_error"]);
    if (router) {
        NSString *value = dhcpError.length ? @"Error" : ![self wgFlag:@"dhcp_enabled"] ? @"Off"
            : [self wgFlag:@"dhcp_active"] ? @"On" : @"No Cable";
        [rows addObject:[FRKListItem key:@"dhcp" title:@"DHCP Server" value:value action:^{ [weak wgToggleDHCP]; }]];
    }
    if (dhcpError.length)
        [rows addObject:[[FRKListItem key:@"dhcperror" title:@"DHCP Error Details" value:nil
                                   action:^{ [weak wgAlert:@"DHCP Server" message:dhcpError]; }] withChevron]];

    [rows addObject:[FRKListItem header:@"Configuration" value:nil]];
    [rows addObject:delete];

    NSString *statsError = FRKString(_state[@"error"]);
    [rows addObject:[FRKListItem header:@"Traffic" value:@"Received / Sent"]];
    if (statsError.length) {
        [rows addObject:[[FRKListItem key:@"statserror" title:@"Statistics Unavailable" value:nil
                                   action:^{ [weak wgAlert:@"Statistics Unavailable" message:statsError]; }] withChevron]];
        return rows;
    }
    NSArray *peers = [_state[@"peers"] isKindOfClass:[NSArray class]] ? _state[@"peers"] : @[];
    unsigned long long received = 0, sent = 0;
    NSMutableArray *each = [NSMutableArray array];
    for (id peer in peers) {
        if (![peer isKindOfClass:[NSDictionary class]]) continue;
        unsigned long long rx = [peer[@"rx_bytes"] unsignedLongLongValue], tx = [peer[@"tx_bytes"] unsignedLongLongValue];
        received += rx;
        sent += tx;
        [each addObject:WGInfo([NSString stringWithFormat:@"Peer %lu", (unsigned long)each.count + 1],
                               [NSString stringWithFormat:@"%@ / %@", WGFormatBytes(rx), WGFormatBytes(tx)])];
    }
    if (each.count != 1)
        [rows addObject:WGInfo(@"All Peers", [NSString stringWithFormat:@"%@ / %@", WGFormatBytes(received), WGFormatBytes(sent)])];
    [rows addObjectsFromArray:each];
    return rows;
}

@end
