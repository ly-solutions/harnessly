#import <AppKit/AppKit.h>
#include <stdbool.h>

extern void hl_cef_prepare_update(void);
extern void hl_cef_publish_update(const char *version, const char *note);

// These public selectors are from Sparkle 2.10.1. Load the framework only
// in the desktop process, so CEF helpers have no updater dependency.
@protocol DesktopSparkleUpdater
- (instancetype)initWithHostBundle:(NSBundle *)host applicationBundle:(NSBundle *)app
                        userDriver:(id)driver delegate:(id)delegate;
- (BOOL)startUpdater:(NSError **)error;
- (BOOL)canCheckForUpdates;
- (void)checkForUpdates;
- (void)checkForUpdatesInBackground;
@end

@protocol DesktopSparkleItem
- (NSString *)versionString;
- (NSString *)displayVersionString;
- (NSString *)itemDescription;
- (NSString *)itemDescriptionFormat;
- (BOOL)isInformationOnlyUpdate;
@end

@protocol DesktopSparkleState
- (NSInteger)stage;
@end

@protocol DesktopSparklePermissionResponse
- (instancetype)initWithAutomaticUpdateChecks:(BOOL)checks sendSystemProfile:(BOOL)profile;
@end

enum { UpdateInstall = 1, UpdateDismiss = 2, UpdateInstalling = 2 };
static NSString *const DismissedVersionKey = @"HarnesslyHiddenUpdateVersion";

@interface DesktopUpdates : NSObject
@property id<DesktopSparkleUpdater> updater;
@property NSMapTable<NSWindow *, NSTitlebarAccessoryViewController *> *windows;
@property NSHashTable<NSWindow *> *incompatible;
@property NSString *version;
@property NSString *note;
@property NSString *restartVersion;
@property BOOL quitOnClose;
- (void)refresh;
- (BOOL)choose:(NSString *)action version:(NSString *)version;
@end

static DesktopUpdates *updates;

@implementation DesktopUpdates
- (instancetype)init {
    self = [super init];
    if (self) {
        _windows = [NSMapTable weakToStrongObjectsMapTable];
        _incompatible = [NSHashTable weakObjectsHashTable];
    }
    return self;
}

- (BOOL)visible {
    return self.version != nil &&
        ![self.version isEqualToString:[NSUserDefaults.standardUserDefaults stringForKey:DismissedVersionKey]];
}

- (NSButton *)button:(NSString *)title action:(SEL)action {
    NSButton *button = [NSButton buttonWithTitle:title target:self action:action];
    button.bezelStyle = NSBezelStyleRounded;
    button.controlSize = NSControlSizeSmall;
    button.identifier = self.version;
    return button;
}

- (void)refreshWindow:(NSWindow *)window {
    NSTitlebarAccessoryViewController *old = [self.windows objectForKey:window];
    if (old) {
        NSUInteger index = [window.titlebarAccessoryViewControllers indexOfObjectIdenticalTo:old];
        if (index != NSNotFound) [window removeTitlebarAccessoryViewControllerAtIndex:index];
    }
    // Keep an entry for each live window, including windows with no banner.
    NSTitlebarAccessoryViewController *accessory = [NSTitlebarAccessoryViewController new];
    [self.windows setObject:accessory forKey:window];
    BOOL required = [self.incompatible containsObject:window];
    if (![self visible] && !required) return;

    NSString *title = required ? @"Нужен перезапуск Harnessly" : @"Есть обновление harnessly";
    NSTextField *label = [NSTextField labelWithString:title];
    label.font = [NSFont systemFontOfSize:12 weight:NSFontWeightMedium];
    label.toolTip = self.note;
    NSStackView *row = [NSStackView stackViewWithViews:@[label]];
    row.spacing = 8;
    if (self.version) {
        [row addArrangedSubview:[self button:@"Перезапустить" action:@selector(restart:)]];
        [row addArrangedSubview:[self button:@"При выходе" action:@selector(onQuit:)]];
        NSButton *dismiss = [self button:@"✕" action:@selector(dismiss:)];
        dismiss.accessibilityLabel = @"Скрыть до следующей версии";
        [row addArrangedSubview:dismiss];
    } else if (self.updater) {
        [row addArrangedSubview:[self button:@"Проверить обновления" action:@selector(check:)]];
    }
    NSView *container = [[NSView alloc] initWithFrame:NSMakeRect(0, 0, MAX(440, row.fittingSize.width + 24), 34)];
    row.translatesAutoresizingMaskIntoConstraints = NO;
    [container addSubview:row];
    [NSLayoutConstraint activateConstraints:@[
        [row.centerXAnchor constraintEqualToAnchor:container.centerXAnchor],
        [row.centerYAnchor constraintEqualToAnchor:container.centerYAnchor],
    ]];
    accessory.view = container;
    accessory.layoutAttribute = NSLayoutAttributeBottom;
    [window addTitlebarAccessoryViewController:accessory];
}

- (void)refresh {
    for (NSWindow *window in self.windows.keyEnumerator.allObjects) [self refreshWindow:window];
    const char *version = [self visible] ? self.version.UTF8String : NULL;
    hl_cef_publish_update(version, version ? self.note.UTF8String : NULL);
}

- (void)check:(id)sender {
    if ([self.updater canCheckForUpdates]) [self.updater checkForUpdatesInBackground];
}

- (void)restart:(NSButton *)sender { [self choose:@"restart" version:sender.identifier]; }
- (void)onQuit:(NSButton *)sender { [self choose:@"onQuit" version:sender.identifier]; }
- (void)dismiss:(NSButton *)sender { [self choose:@"dismiss" version:sender.identifier]; }

- (BOOL)choose:(NSString *)action version:(NSString *)version {
    if (!self.version || ![self.version isEqualToString:version]) return NO;
    if ([action isEqualToString:@"restart"]) {
        if (self.restartVersion) return NO;
        self.restartVersion = version;
        if ([self.updater canCheckForUpdates]) [self.updater checkForUpdates];
    } else if ([action isEqualToString:@"onQuit"] || [action isEqualToString:@"dismiss"]) {
        if ([action isEqualToString:@"onQuit"]) self.quitOnClose = YES;
        [NSUserDefaults.standardUserDefaults setObject:version forKey:DismissedVersionKey];
        [self refresh];
    } else {
        return NO;
    }
    return YES;
}

- (void)ready:(id<DesktopSparkleItem>)item {
    NSString *version = item.versionString;
    if (version.length == 0 || version.length > 64) return;
    self.version = version;
    NSString *description = [item.itemDescriptionFormat isEqualToString:@"plain-text"] ? item.itemDescription : nil;
    self.note = description.length > 512 ? [description substringToIndex:512] :
        (description ?: item.displayVersionString ?: version);
    [self refresh];
    NSLog(@"Harnessly update ready: %@", version);
#if HARNESSLY_SPARKLE_SMOKE
    NSString *directory = NSProcessInfo.processInfo.environment[@"HARNESSLY_SPARKLE_SMOKE_DIR"];
    if (directory) {
        BOOL banner = NO;
        for (NSWindow *window in self.windows.keyEnumerator.allObjects) {
            if ([window.titlebarAccessoryViewControllers containsObject:[self.windows objectForKey:window]]) banner = YES;
        }
        NSDictionary *state = @{@"version": version, @"banner": @(banner)};
        NSData *bytes = [NSJSONSerialization dataWithJSONObject:state options:0 error:nil];
        [bytes writeToFile:[directory stringByAppendingPathComponent:@"ready.json"] atomically:YES];
    }
#endif
}

- (BOOL)updater:(id)updater willInstallUpdateOnQuit:(id<DesktopSparkleItem>)item
            immediateInstallationBlock:(void (^)(void))install {
    [self ready:item];
    // Sparkle retains the prepared installer on quit and continues to check
    // the feed. A newer release can replace a dismissed one.
    return NO;
}

- (void)updater:(id)updater willInstallUpdate:(id)item { hl_cef_prepare_update(); }

- (void)updater:(id)updater didFinishUpdateCycleForUpdateCheck:(NSInteger)check error:(NSError *)error {
    if (!self.restartVersion) return;
    if (error || check == 0) {
        self.restartVersion = nil;
        [self refresh];
        return;
    }
    // The restart button can be clicked before the automatic cycle finishes.
    dispatch_async(dispatch_get_main_queue(), ^{
        if (self.restartVersion && [self.updater canCheckForUpdates]) [self.updater checkForUpdates];
    });
}

- (void)showUpdatePermissionRequest:(id)request reply:(void (^)(id))reply {
    Class response = NSClassFromString(@"SUUpdatePermissionResponse");
    // Defaults are supplied in the signed Info.plist. This handles a reset
    // of Sparkle's defaults without putting an updater window on screen.
    reply([(id<DesktopSparklePermissionResponse>)[response alloc]
        initWithAutomaticUpdateChecks:YES sendSystemProfile:NO]);
}
- (void)showUserInitiatedUpdateCheckWithCancellation:(void (^)(void))cancel {}
- (void)showUpdateFoundWithAppcastItem:(id<DesktopSparkleItem>)item state:(id<DesktopSparkleState>)state
                              reply:(void (^)(NSInteger))reply {
    if (state.stage == UpdateInstalling) [self ready:item];
    BOOL install = state.stage == UpdateInstalling && [item.versionString isEqualToString:self.restartVersion];
    if (self.restartVersion) self.restartVersion = nil;
    if (install) hl_cef_prepare_update();
    reply(install ? UpdateInstall : UpdateDismiss);
}
- (void)showUpdateReleaseNotesWithDownloadData:(id)data {}
- (void)showUpdateReleaseNotesFailedToDownloadWithError:(NSError *)error {}
- (void)showUpdateNotFoundWithError:(NSError *)error acknowledgement:(void (^)(void))done { done(); }
- (void)showUpdaterError:(NSError *)error acknowledgement:(void (^)(void))done {
    NSLog(@"Harnessly update error: %@", error);
    done();
}
- (void)showDownloadInitiatedWithCancellation:(void (^)(void))cancel {}
- (void)showDownloadDidReceiveExpectedContentLength:(uint64_t)length {}
- (void)showDownloadDidReceiveDataOfLength:(uint64_t)length {}
- (void)showDownloadDidStartExtractingUpdate {}
- (void)showExtractionReceivedProgress:(double)progress {}
- (void)showReadyToInstallAndRelaunch:(void (^)(NSInteger))reply { reply(UpdateDismiss); }
- (void)showInstallingUpdateWithApplicationTerminated:(BOOL)terminated
                      retryTerminatingApplication:(void (^)(void))retry {}
- (void)showUpdateInstalledAndRelaunched:(BOOL)relaunched acknowledgement:(void (^)(void))done { done(); }
- (void)dismissUpdateInstallation {}
@end

bool hl_cef_start_updates(void) {
    if (!updates) updates = [DesktopUpdates new];
    if (updates.updater) return true;
    NSBundle *app = NSBundle.mainBundle;
    NSURL *feed = [NSURL URLWithString:[app objectForInfoDictionaryKey:@"SUFeedURL"] ?: @""];
    if (![feed.scheme isEqualToString:@"https"] || [app objectForInfoDictionaryKey:@"SUPublicEDKey"] == nil) return false;
    NSURL *frameworkURL = [app.privateFrameworksURL URLByAppendingPathComponent:@"Sparkle.framework" isDirectory:YES];
    NSBundle *bundle = [NSBundle bundleWithURL:frameworkURL];
    NSError *error = nil;
    if (![bundle loadAndReturnError:&error]) {
        NSLog(@"Could not load the bundled Sparkle framework: %@", error.localizedDescription);
        return false;
    }
    Class type = NSClassFromString(@"SPUUpdater");
    updates.updater = [(id<DesktopSparkleUpdater>)[type alloc] initWithHostBundle:app applicationBundle:app
        userDriver:updates delegate:updates];
    if (![updates.updater startUpdater:&error]) {
        NSLog(@"Could not start Sparkle: %@", error.localizedDescription);
        updates.updater = nil;
        return false;
    }
#if HARNESSLY_SPARKLE_SMOKE
    NSString *directory = NSProcessInfo.processInfo.environment[@"HARNESSLY_SPARKLE_SMOKE_DIR"];
    if (directory) {
        [updates.updater checkForUpdatesInBackground];
        [NSTimer scheduledTimerWithTimeInterval:0.2 repeats:YES block:^(NSTimer *timer) {
            NSString *file = [directory stringByAppendingPathComponent:@"action"];
            NSString *action = [NSString stringWithContentsOfFile:file encoding:NSUTF8StringEncoding error:nil];
            if (!action) return;
            [NSFileManager.defaultManager removeItemAtPath:file error:nil];
            if ([action isEqualToString:@"quit"]) {
                [timer invalidate];
                [NSApp terminate:nil];
                return;
            }
            if ([action isEqualToString:@"close"]) {
                [NSApp.keyWindow performClose:nil];
                return;
            }
            if ([updates choose:action version:updates.version]) {
                NSString *result = [updates visible] ? @"visible" : @"hidden";
                [result writeToFile:[directory stringByAppendingPathComponent:@"action-result"]
                       atomically:YES encoding:NSUTF8StringEncoding error:nil];
            }
        }];
    }
#endif
    return true;
}

void hl_cef_check_for_updates(void) { [updates check:nil]; }

void hl_cef_update_window(void *handle, bool requires_restart) {
    if (!updates) updates = [DesktopUpdates new];
    NSWindow *window = (__bridge NSWindow *)handle;
    if (requires_restart) [updates.incompatible addObject:window];
    else [updates.incompatible removeObject:window];
    [updates refreshWindow:window];
}

bool hl_cef_quit_when_closing(void) { return updates.quitOnClose && updates.version != nil; }

bool hl_cef_update_action(const char *version, const char *action) {
    return [updates choose:[NSString stringWithUTF8String:action] version:[NSString stringWithUTF8String:version]];
}
