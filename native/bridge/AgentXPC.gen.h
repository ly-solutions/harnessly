// Generated from native/bridge/agent-xpc.schema.json by tools/native-agent-xpc.mjs.

#import <Foundation/Foundation.h>

NS_ASSUME_NONNULL_BEGIN

static const uint32_t HLAgentXPCVersion = 1;
static NSString *const HLAgentMachService = @"ru.harnessly.desktop.agent";
static NSString *const HLDesktopIdentifier = @"ru.harnessly.desktop";
static NSString *const HLAgentBackgroundArgument = @"--agent-background";

@protocol HLAgentControl
- (void)attachWithReply:(void (^)(uint32_t version))reply;
- (void)updateWorkspace:(NSData *)request reply:(void (^)(NSData *response))reply;
- (void)permissions:(NSData *)request reply:(void (^)(NSData *response))reply;
- (void)requestPermission:(NSData *)request reply:(void (^)(NSData *response))reply;
- (void)access:(NSData *)request reply:(void (^)(NSData *response))reply;
@optional
- (void)desktopUpdate:(NSData *)request reply:(void (^)(NSData *response))reply;
@end

@protocol HLAppBrowser
- (void)invoke:(NSData *)request reply:(void (^)(NSData *response))reply;
@optional
- (void)updateAction:(NSData *)request reply:(void (^)(NSData *response))reply;
- (void)desktopRequestDecision:(NSData *)request reply:(void (^)(NSData *response))reply;
- (void)questionAnswer:(NSData *)request reply:(void (^)(NSData *response))reply;
- (void)devicePermissionDecision:(NSData *)request reply:(void (^)(NSData *response))reply;
- (void)notchFileAttachment:(NSData *)request reply:(void (^)(NSData *response))reply;
@end

NS_ASSUME_NONNULL_END
