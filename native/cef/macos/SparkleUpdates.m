#import <Foundation/Foundation.h>
#include <stdbool.h>

extern void hl_cef_prepare_update(void);

// Sparkle ships in the release bundle. Keep it out of the CEF helper
// executable's load commands so renderer processes never load the updater.
@protocol DesktopSparkleController
- (instancetype)initWithStartingUpdater:(BOOL)start updaterDelegate:(id)delegate userDriverDelegate:(id)driver;
- (void)checkForUpdates:(id)sender;
@end

@interface DesktopUpdateDelegate : NSObject
@end

@implementation DesktopUpdateDelegate
- (void)updater:(id)updater willInstallUpdate:(id)item {
    (void)updater;
    (void)item;
    hl_cef_prepare_update();
}
@end

static id<DesktopSparkleController> controller;
static DesktopUpdateDelegate *updateDelegate;

bool hl_cef_start_updates(void) {
    if (controller) {
        return true;
    }
    NSBundle *app = NSBundle.mainBundle;
    NSURL *feed = [NSURL URLWithString:[app objectForInfoDictionaryKey:@"SUFeedURL"] ?: @""];
    if (![feed.scheme isEqualToString:@"https"] || [app objectForInfoDictionaryKey:@"SUPublicEDKey"] == nil) {
        return false;
    }
    NSURL *frameworkURL = [app.privateFrameworksURL URLByAppendingPathComponent:@"Sparkle.framework" isDirectory:YES];
    NSBundle *bundle = [NSBundle bundleWithURL:frameworkURL];
    NSError *error = nil;
    if (![bundle loadAndReturnError:&error]) {
        NSLog(@"Could not load the bundled Sparkle framework: %@", error.localizedDescription);
        return false;
    }
    Class type = NSClassFromString(@"SPUStandardUpdaterController");
    if (type == Nil) {
        return false;
    }
    updateDelegate = [DesktopUpdateDelegate new];
    controller = [(id<DesktopSparkleController>)[type alloc] initWithStartingUpdater:YES updaterDelegate:updateDelegate userDriverDelegate:nil];
    return controller != nil;
}

void hl_cef_check_for_updates(void) {
    [controller checkForUpdates:nil];
}
