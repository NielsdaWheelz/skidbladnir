//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <CoreServices/CoreServices.h>
#import <UserNotifications/UserNotifications.h>
#include <math.h>
#include <sys/stat.h>
#include <unistd.h>
#import "native.h"

extern void goSkidNativeEvent(char *encoded);

static NSURL *ApplicationURL(const char *application_path, BOOL resolveGeneration) {
    NSString *path = [NSString stringWithUTF8String:application_path];
    if (!path.isAbsolutePath || ![path.pathExtension isEqual:@"app"]) return nil;
    NSURL *url = [NSURL fileURLWithPath:path isDirectory:YES].URLByStandardizingPath;
    if (resolveGeneration) url = url.URLByResolvingSymlinksInPath;
    NSBundle *bundle = [NSBundle bundleWithURL:url];
    if (![bundle.bundleIdentifier isEqual:@"dev.niels.skidbladnir"] ||
        ![bundle.infoDictionary[@"CFBundlePackageType"] isEqual:@"APPL"] ||
        ![bundle.infoDictionary[@"CFBundleExecutable"] isEqual:@"skid-notifications"]) return nil;
    return url;
}

static BOOL MatchesFile(NSURL *url, const struct stat *expected) {
    struct stat actual;
    return url.isFileURL && stat(url.fileSystemRepresentation, &actual) == 0 &&
        actual.st_dev == expected->st_dev && actual.st_ino == expected->st_ino;
}

static NSArray<NSRunningApplication *> *ApplicationsForFiles(const struct stat *bundle, const struct stat *executable) {
    NSMutableArray<NSRunningApplication *> *matches = [NSMutableArray new];
    for (NSRunningApplication *app in NSWorkspace.sharedWorkspace.runningApplications) {
        if (!app.isTerminated && app.processIdentifier != getpid() &&
            [app.bundleIdentifier isEqual:@"dev.niels.skidbladnir"] &&
            MatchesFile(app.bundleURL, bundle) && MatchesFile(app.executableURL, executable)) [matches addObject:app];
    }
    return matches;
}

int32_t skid_native_register(const char *application_path) {
    @autoreleasepool {
        // Launch Services receives the caller's registered location.
        NSURL *url = ApplicationURL(application_path, NO);
        if (url == nil) return paramErr;
        return LSRegisterURL((__bridge CFURLRef)url, true);
    }
}

int32_t skid_native_stop_application(const char *application_path) {
    @autoreleasepool {
        NSTimeInterval deadline = NSProcessInfo.processInfo.systemUptime + 3.0;
        // Capture the selected generation once, even when the caller supplied current/Skid.app.
        NSURL *url = ApplicationURL(application_path, YES);
        NSURL *executable = [url URLByAppendingPathComponent:@"Contents/MacOS/skid-notifications"];
        struct stat bundleFile, executableFile;
        if (url == nil || stat(url.fileSystemRepresentation, &bundleFile) != 0 || !S_ISDIR(bundleFile.st_mode) ||
            stat(executable.fileSystemRepresentation, &executableFile) != 0 || !S_ISREG(executableFile.st_mode)) return 1;
        NSArray<NSRunningApplication *> *apps = ApplicationsForFiles(&bundleFile, &executableFile);
        for (NSRunningApplication *app in apps) {
            if (NSProcessInfo.processInfo.systemUptime >= deadline || ![app terminate]) return 1;
        }
        while (NSProcessInfo.processInfo.systemUptime < deadline) {
            BOOL exited = YES;
            for (NSRunningApplication *app in apps) if (!app.isTerminated) exited = NO;
            if (exited && ApplicationsForFiles(&bundleFile, &executableFile).count == 0) return 0;
            NSTimeInterval remaining = deadline - NSProcessInfo.processInfo.systemUptime;
            if (remaining <= 0) return 1;
            // Cocoa refreshes application state only when its main run loop advances.
            if (![NSRunLoop.currentRunLoop runMode:NSDefaultRunLoopMode beforeDate:
                  [NSDate dateWithTimeIntervalSinceNow:fmin(0.02, remaining)]]) return 1;
        }
        return 1;
    }
}

static void Emit(NSDictionary *event) {
    NSData *data = [NSJSONSerialization dataWithJSONObject:event options:0 error:nil];
    if (data != nil) {
        NSString *encoded = [[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding];
        goSkidNativeEvent((char *)encoded.UTF8String);
    }
}

static void Reply(uint64_t request, BOOL ok, id value) {
    Emit(@{@"kind": @"result", @"request": @(request), @"ok": @(ok), @"value": value ?: @{}});
}

// An older build's notice lacks machine: it reads as an unknown machine and
// is cancelled on the first fresh state.
static NSDictionary *Notice(UNNotificationRequest *request) {
    NSDictionary *metadata = request.content.userInfo;
    if (![metadata[@"episode"] isKindOfClass:NSNumber.class] ||
        ![metadata[@"slot"] isEqual:request.identifier]) return nil;
    NSString *machine = [metadata[@"machine"] isKindOfClass:NSString.class] ? metadata[@"machine"] : @"";
    NSString *ref = [metadata[@"ref"] isKindOfClass:NSString.class] ? metadata[@"ref"] : @"";
    return @{@"slot": request.identifier, @"machine": machine, @"ref": ref,
             @"episode": metadata[@"episode"], @"title": request.content.title,
             @"body": request.content.body};
}

// One nonmodal recovery window owns one failed click and its exact command.
@interface SkidRecoveryWindow : NSWindow
@property(nonatomic) uint64_t request;
@property(nonatomic, copy) NSString *command;
- (void)copyCommand:(id)sender;
@end

@implementation SkidRecoveryWindow
- (void)copyCommand:(id)sender {
    [NSPasteboard.generalPasteboard clearContents];
    [NSPasteboard.generalPasteboard setString:self.command forType:NSPasteboardTypeString];
    [self close];
}
@end

@interface SkidDelegate : NSObject <NSApplicationDelegate, NSWindowDelegate, UNUserNotificationCenterDelegate>
@property(nonatomic) NSWindow *setupWindow;
@property(nonatomic) NSTextField *health;
@property(nonatomic) NSMutableSet<SkidRecoveryWindow *> *recoveryWindows;
- (void)showRecovery:(uint64_t)request message:(NSString *)message command:(NSString *)command;
- (void)showWindow;
@end

@implementation SkidDelegate
- (void)applicationDidFinishLaunching:(NSNotification *)notification {
    UNUserNotificationCenter *center = UNUserNotificationCenter.currentNotificationCenter;
    UNNotificationCategory *category = [UNNotificationCategory categoryWithIdentifier:@"needs-input"
        actions:@[] intentIdentifiers:@[] options:UNNotificationCategoryOptionCustomDismissAction];
    [center setNotificationCategories:[NSSet setWithObject:category]];
    [NSWorkspace.sharedWorkspace.notificationCenter addObserverForName:NSWorkspaceDidWakeNotification
        object:nil queue:NSOperationQueue.mainQueue usingBlock:^(NSNotification *notice) {
            Emit(@{@"kind": @"wake"});
        }];
    Emit(@{@"kind": @"ready"});
}

- (BOOL)applicationShouldHandleReopen:(NSApplication *)application hasVisibleWindows:(BOOL)visible {
    return NO;
}

- (BOOL)applicationShouldTerminateAfterLastWindowClosed:(NSApplication *)application { return NO; }

- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)application {
    Emit(@{@"kind": @"quit"});
    return NSTerminateCancel;
}

- (void)applicationWillTerminate:(NSNotification *)notification { Emit(@{@"kind": @"quit"}); }

- (void)userNotificationCenter:(UNUserNotificationCenter *)center
      willPresentNotification:(UNNotification *)notification
        withCompletionHandler:(void (^)(UNNotificationPresentationOptions))completion {
    if (notification.request.content.interruptionLevel == UNNotificationInterruptionLevelPassive) {
        completion(UNNotificationPresentationOptionList);
    } else {
        completion(UNNotificationPresentationOptionBanner | UNNotificationPresentationOptionList |
                   UNNotificationPresentationOptionSound);
    }
}

- (void)userNotificationCenter:(UNUserNotificationCenter *)center
       didReceiveNotificationResponse:(UNNotificationResponse *)response
                withCompletionHandler:(void (^)(void))completion {
    NSDictionary *notice = Notice(response.notification.request);
    if (notice != nil) {
        NSString *kind = [response.actionIdentifier isEqual:UNNotificationDismissActionIdentifier] ?
            @"dismiss" : @"click";
        Emit(@{@"kind": kind, @"slot": notice[@"slot"], @"episode": notice[@"episode"],
               @"ref": notice[@"ref"]});
    }
    completion();
}

- (void)showWindow {
    if (self.setupWindow == nil) {
        NSRect frame = NSMakeRect(0, 0, 450, 206);
        self.setupWindow = [[NSWindow alloc] initWithContentRect:frame
            styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable
            backing:NSBackingStoreBuffered defer:NO];
        self.setupWindow.title = @"skid notifications";
        self.setupWindow.releasedWhenClosed = NO;
        [self.setupWindow center];
        NSView *content = self.setupWindow.contentView;
        self.health = [NSTextField wrappingLabelWithString:@"notification setup required."];
        self.health.frame = NSMakeRect(24, 131, 402, 50);
        [content addSubview:self.health];
        NSTextField *instructions = [NSTextField wrappingLabelWithString:
            @"keep tailscale connected. notification setup uses the active hub in skid’s fleet configuration."];
        instructions.frame = NSMakeRect(24, 81, 402, 48);
        [content addSubview:instructions];
        NSArray<NSString *> *titles = @[@"allow notifications", @"open notification settings"];
        SEL actions[] = {@selector(allow:), @selector(settings:)};
        for (NSUInteger index = 0; index < titles.count; index++) {
            NSButton *button = [NSButton buttonWithTitle:titles[index] target:self action:actions[index]];
            button.frame = NSMakeRect(24, 51 - index * 29, 270, 26);
            [content addSubview:button];
        }
    }
    [self.setupWindow makeKeyAndOrderFront:nil];
    [NSApp activateIgnoringOtherApps:YES];
    Emit(@{@"kind": @"setup"});
}

- (void)showRecovery:(uint64_t)request message:(NSString *)message command:(NSString *)command {
    CGFloat width = 450, height = command.length ? 166 : 124;
    SkidRecoveryWindow *window = [[SkidRecoveryWindow alloc] initWithContentRect:NSMakeRect(0, 0, width, height)
        styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable backing:NSBackingStoreBuffered defer:NO];
    window.request = request;
    window.command = command;
    window.title = @"skid notifications";
    window.releasedWhenClosed = NO;
    window.delegate = self;

    NSTextField *label = [NSTextField wrappingLabelWithString:message];
    label.frame = NSMakeRect(20, height - 74, width - 40, 54);
    label.selectable = YES;
    [window.contentView addSubview:label];
    if (command.length) {
        NSTextField *field = [NSTextField textFieldWithString:command];
        field.frame = NSMakeRect(20, 59, width - 40, 24);
        field.font = [NSFont monospacedSystemFontOfSize:NSFont.smallSystemFontSize weight:NSFontWeightRegular];
        field.editable = NO;
        field.selectable = YES;
        field.usesSingleLineMode = YES;
        [field setAccessibilityLabel:@"session command"];
        [window.contentView addSubview:field];
        NSButton *copy = [NSButton buttonWithTitle:@"copy session command" target:window action:@selector(copyCommand:)];
        copy.frame = NSMakeRect(width - 270, 14, 174, 30);
        [window.contentView addSubview:copy];
    }
    NSButton *done = [NSButton buttonWithTitle:@"ok" target:window action:@selector(performClose:)];
    done.frame = NSMakeRect(width - 92, 14, 76, 30);
    done.keyEquivalent = @"\r";
    [window.contentView addSubview:done];
    [self.recoveryWindows addObject:window];
    [window center];
    [window makeKeyAndOrderFront:nil];
    [NSApp activateIgnoringOtherApps:YES];
}

- (void)windowWillClose:(NSNotification *)notification {
    SkidRecoveryWindow *window = notification.object;
    Reply(window.request, YES, @{});
    [self.recoveryWindows removeObject:window];
}

- (void)allow:(id)sender {
    [UNUserNotificationCenter.currentNotificationCenter
        requestAuthorizationWithOptions:UNAuthorizationOptionAlert | UNAuthorizationOptionSound
        completionHandler:^(BOOL allowed, NSError *error) {
            Emit(@{@"kind": @"permission", @"value": @{@"allowed": @(allowed),
                @"errorDomain": error.domain ?: @"", @"errorCode": @(error.code)}});
        }];
}

- (void)settings:(id)sender {
    [NSWorkspace.sharedWorkspace openURL:[NSURL URLWithString:
        @"x-apple.systempreferences:com.apple.Notifications-Settings.extension?id=dev.niels.skidbladnir"]];
}
@end

static SkidDelegate *delegate;

static CFDataRef PresentSetup(CFMessagePortRef port, SInt32 operation, CFDataRef payload, void *info) {
    if (operation != 1) return NULL;
    [delegate showWindow];
    const UInt8 shown = 1;
    return CFDataCreate(NULL, &shown, 1);
}

int skid_native_run(const char *port_name) {
    @autoreleasepool {
        NSString *name = @(port_name);
        CFMessagePortRef port = CFMessagePortCreateLocal(NULL, (__bridge CFStringRef)name, PresentSetup, NULL, NULL);
        if (port == NULL) return 0;
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        delegate = [SkidDelegate new];
        delegate.recoveryWindows = [NSMutableSet set];
        NSApp.delegate = delegate;
        UNUserNotificationCenter.currentNotificationCenter.delegate = delegate;
        CFMessagePortSetDispatchQueue(port, dispatch_get_main_queue());
        [NSApp run];
        CFMessagePortInvalidate(port);
        CFRelease(port);
        return 1;
    }
}

void skid_native_stop(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [NSApp stop:nil];
        NSEvent *event = [NSEvent otherEventWithType:NSEventTypeApplicationDefined
            location:NSZeroPoint modifierFlags:0 timestamp:0 windowNumber:0 context:nil
            subtype:0 data1:0 data2:0];
        [NSApp postEvent:event atStart:NO];
    });
}

// Apple requires a running target and an off-main permission check. Opening
// the application does not dispatch the selected session's command.
static void AuthorizeTerminal(uint64_t request, NSString *bundle) {
    void (^authorize)(NSRunningApplication *) = ^(NSRunningApplication *app) {
        if (app == nil || ![app.bundleIdentifier isEqual:bundle]) {
            Reply(request, YES, @"unavailable");
            return;
        }
        dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
            NSAppleEventDescriptor *target = [NSAppleEventDescriptor descriptorWithProcessIdentifier:app.processIdentifier];
            OSStatus status = AEDeterminePermissionToAutomateTarget(target.aeDesc, typeWildCard, typeWildCard, true);
            Reply(request, YES, status == noErr ? @"allowed" :
                  status == errAEEventNotPermitted ? @"denied" : @"unavailable");
        });
    };
    NSRunningApplication *running = [NSRunningApplication runningApplicationsWithBundleIdentifier:bundle].firstObject;
    if (running != nil) {
        authorize(running);
        return;
    }
    NSWorkspace *workspace = NSWorkspace.sharedWorkspace;
    NSURL *url = [workspace URLForApplicationWithBundleIdentifier:bundle];
    if (url == nil) {
        Reply(request, YES, @"unavailable");
        return;
    }
    NSWorkspaceOpenConfiguration *config = [NSWorkspaceOpenConfiguration configuration];
    config.activates = NO;
    [workspace openApplicationAtURL:url configuration:config
        completionHandler:^(NSRunningApplication *app, NSError *error) { authorize(app); }];
}

void skid_native_send(uint64_t request, const char *operation, const char *payload) {
    @autoreleasepool {
        NSString *op = [NSString stringWithUTF8String:operation];
        NSData *data = [[NSString stringWithUTF8String:payload] dataUsingEncoding:NSUTF8StringEncoding];
        if ([op isEqual:@"post"]) {
            // UserNotifications permits initiation from any app thread. AppKit
            // and AppleEvents below remain on main.
            NSDictionary *args = [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
            UNMutableNotificationContent *content = [UNMutableNotificationContent new];
            content.title = args[@"title"];
            content.body = args[@"body"];
            content.categoryIdentifier = @"needs-input";
            content.userInfo = @{@"slot": args[@"slot"], @"machine": args[@"machine"], @"ref": args[@"ref"], @"episode": args[@"episode"]};
            BOOL silent = [args[@"silent"] boolValue];
            content.sound = silent ? nil : UNNotificationSound.defaultSound;
            content.interruptionLevel = silent ? UNNotificationInterruptionLevelPassive : UNNotificationInterruptionLevelActive;
            UNNotificationRequest *notice = [UNNotificationRequest requestWithIdentifier:args[@"slot"] content:content trigger:nil];
            [UNUserNotificationCenter.currentNotificationCenter addNotificationRequest:notice withCompletionHandler:^(NSError *error) {
                Reply(request, error == nil, @{});
            }];
            return;
        }
        dispatch_async(dispatch_get_main_queue(), ^{
            id args = [NSJSONSerialization JSONObjectWithData:data options:NSJSONReadingFragmentsAllowed error:nil];
            UNUserNotificationCenter *center = UNUserNotificationCenter.currentNotificationCenter;
            if ([op isEqual:@"permission"]) {
                [center getNotificationSettingsWithCompletionHandler:^(UNNotificationSettings *settings) {
                    BOOL allowed = settings.authorizationStatus == UNAuthorizationStatusAuthorized ||
                        settings.authorizationStatus == UNAuthorizationStatusProvisional;
                    BOOL undetermined = settings.authorizationStatus == UNAuthorizationStatusNotDetermined;
                    Reply(request, YES, @{@"allowed": @(allowed),
                        @"undetermined": @(undetermined)});
                }];
            } else if ([op isEqual:@"inspect"]) {
                [center getPendingNotificationRequestsWithCompletionHandler:^(NSArray<UNNotificationRequest *> *pending) {
                    [center getDeliveredNotificationsWithCompletionHandler:^(NSArray<UNNotification *> *delivered) {
                        NSMutableArray *notices = [NSMutableArray new];
                        for (UNNotificationRequest *item in pending) {
                            NSDictionary *notice = Notice(item);
                            if (notice != nil) [notices addObject:notice];
                        }
                        for (UNNotification *item in delivered) {
                            NSDictionary *notice = Notice(item.request);
                            if (notice != nil) [notices addObject:notice];
                        }
                        Reply(request, YES, notices);
                    }];
                }];
            } else if ([op isEqual:@"cancel"]) {
                NSArray *identifiers = @[args[@"slot"]];
                [center removePendingNotificationRequestsWithIdentifiers:identifiers];
                [center removeDeliveredNotificationsWithIdentifiers:identifiers];
                Reply(request, YES, @{});
            } else if ([op isEqual:@"authorizeTerminal"]) {
                AuthorizeTerminal(request, args);
            } else if ([op isEqual:@"launch"]) {
                NSDictionary *error = nil;
                NSAppleScript *script = [[NSAppleScript alloc] initWithSource:args[@"script"]];
                if (![script compileAndReturnError:&error]) {
                    Reply(request, YES, @"unavailable");
                    return;
                }
                // Pass the exact shell command as data to the local script's run handler.
                NSAppleEventDescriptor *run = [NSAppleEventDescriptor appleEventWithEventClass:kCoreEventClass
                    eventID:kAEOpenApplication targetDescriptor:nil returnID:kAutoGenerateReturnID transactionID:kAnyTransactionID];
                NSAppleEventDescriptor *arguments = [NSAppleEventDescriptor listDescriptor];
                [arguments insertDescriptor:[NSAppleEventDescriptor descriptorWithString:args[@"command"]] atIndex:1];
                [run setParamDescriptor:arguments forKeyword:keyDirectObject];
                NSAppleEventDescriptor *answer = [script executeAppleEvent:run error:&error];
                NSInteger code = [error[NSAppleScriptErrorNumber] integerValue];
                Reply(request, YES, answer.stringValue ?: (code == errAEEventNotPermitted ? @"denied" : @"unknown"));
            } else if ([op isEqual:@"health"]) {
                if (delegate.health != nil) delegate.health.stringValue = args[@"text"];
                Reply(request, YES, @{});
            } else if ([op isEqual:@"error"]) {
                [delegate showRecovery:request message:args[@"text"] command:args[@"command"]];
            } else {
                Reply(request, NO, @{});
            }
        });
    }
}
