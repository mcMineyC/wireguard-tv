#import "WGPortal.h"
#import <spawn.h>
#import <string.h>

extern char **environ;

static NSString *const kBase = @"http://127.0.0.1:8766";
static const char *const kLauncher = "/usr/local/bin/wg-config-portal-launcher";

@implementation WGPortal

// Not FRKHTTPClient: that drops the body of an error reply, and the portal explains its errors there.
+ (void)request:(NSString *)method path:(NSString *)path body:(id)body timeout:(NSTimeInterval)timeout done:(WGPortalDone)done {
    NSMutableURLRequest *req = [NSMutableURLRequest requestWithURL:[NSURL URLWithString:[kBase stringByAppendingString:path]]
        cachePolicy:NSURLRequestReloadIgnoringLocalCacheData timeoutInterval:timeout];
    req.HTTPMethod = method;
    if (body) {
        req.HTTPBody = [NSJSONSerialization dataWithJSONObject:body options:0 error:NULL];
        [req setValue:@"application/json" forHTTPHeaderField:@"Content-Type"];
    }
    [[[NSURLSession sharedSession] dataTaskWithRequest:req completionHandler:^(NSData *data, NSURLResponse *resp, NSError *err) {
        NSInteger status = err ? 0 : [(NSHTTPURLResponse *)resp statusCode];
        NSString *message = err.localizedDescription;
        if (!err && (status < 200 || status >= 300)) {
            message = [[[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding]
                stringByTrimmingCharactersInSet:[NSCharacterSet whitespaceAndNewlineCharacterSet]];
        }
        dispatch_async(dispatch_get_main_queue(), ^{ done(data, status, message); });
    }] resume];
}

+ (NSString *)launch {
    pid_t pid;
    char *const arguments[] = {(char *)kLauncher, NULL};
    int error = posix_spawn(&pid, kLauncher, NULL, NULL, arguments, environ);
    if (!error) return nil;
    FRKLog(@"could not start the portal: %s", strerror(error));
    return [NSString stringWithFormat:@"Could not start the portal: %s", strerror(error)];
}

@end

NSString *WGFormatBytes(unsigned long long bytes) {
    static const char *units[] = {"B", "KB", "MB", "GB", "TB"};
    double value = (double)bytes;
    NSUInteger unit = 0;
    while (value >= 1024.0 && unit < 4) { value /= 1024.0; ++unit; }
    if (unit == 0) return [NSString stringWithFormat:@"%llu B", bytes];
    return [NSString stringWithFormat:@"%.1f %s", value, units[unit]];
}
