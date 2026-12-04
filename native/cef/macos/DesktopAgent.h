#import "../../bridge/AgentXPC.gen.h"
#import <stddef.h>

typedef void (*HLDesktopByteReply)(const void *bytes, ptrdiff_t count, void *context);
void hl_cef_invoke_browser(const void *bytes, ptrdiff_t count, HLDesktopByteReply reply, void *context);
void hl_cef_desktop_request_decision(const void *bytes, ptrdiff_t count, HLDesktopByteReply reply, void *context);
void hl_cef_notification_open(const void *bytes, ptrdiff_t count);
