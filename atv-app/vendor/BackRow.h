#import <UIKit/UIKit.h>
#import <objc/runtime.h>

#define WG_STUB(name) __attribute__((objc_runtime_name("WGStub_" #name)))
#define WGBR(name) ((Class)objc_getClass(#name))

@class BREvent;

WG_STUB(BRControl)
@interface BRControl : UIView
- (BOOL)brEventAction:(BREvent *)event;
- (void)layoutSubcontrols;
@end

WG_STUB(BRController)
@interface BRController : BRControl
- (id)init;
- (void)wasPushed;
- (void)wasPopped;
- (void)wasExhumed;
- (BOOL)recreateOnReselect;
@end

WG_STUB(BRApplianceInfo)
@interface BRApplianceInfo : NSObject
- (NSString *)key;
- (NSString *)name;
- (NSDictionary *)info;
@end

WG_STUB(BRBaseAppliance)
@interface BRBaseAppliance : NSObject
- (id)init;
- (id)initWithApplianceInfo:(id)info;
- (id)applianceInfo;
@end

@interface BREvent : NSObject
- (int)remoteAction;
- (int)value;
@end

@interface BRWindow : NSObject
+ (CGRect)interfaceFrame;
@end

@interface BRApplianceCategory : NSObject
+ (id)categoryWithName:(NSString *)name identifier:(id)identifier preferredOrder:(float)order;
@end

@interface BRControllerStack : NSObject
- (void)pushController:(id)controller;
- (void)popController;
- (void)popToController:(id)controller;
- (NSArray *)controllers;
@end

@interface BRApplicationStackManager : NSObject
+ (id)singleton;
- (BRControllerStack *)stack;
@end

enum {
    WGRemoteMenu = 1,
    WGRemoteUp = 3,
    WGRemoteDown = 4,
    WGRemoteSelect = 5,
    WGRemoteLeft = 6,
    WGRemoteRight = 7
};
