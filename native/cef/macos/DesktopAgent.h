#import "../../bridge/AgentXPC.gen.h"
#import <stddef.h>
#include <stdbool.h>

typedef void (*HLDesktopByteReply)(const void *bytes, ptrdiff_t count, void *context);
void hl_cef_invoke_browser(const void *bytes, ptrdiff_t count, HLDesktopByteReply reply, void *context);
void hl_cef_answer_question(const void *bytes, ptrdiff_t count, HLDesktopByteReply reply, void *context);
void hl_cef_attach_notch_file(const void *bytes, ptrdiff_t count, HLDesktopByteReply reply, void *context);
void hl_cef_desktop_request_decision(const void *bytes, ptrdiff_t count, HLDesktopByteReply reply, void *context);
void hl_cef_device_permission_decision(const void *bytes, ptrdiff_t count, HLDesktopByteReply reply, void *context);
void hl_cef_notification_open(const void *bytes, ptrdiff_t count);
bool hl_cef_update_action(const char *version, const char *action);
void hl_cef_exit_to_install(void);
