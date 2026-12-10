#import "../bridge/AgentXPC.gen.h"
#import <stdbool.h>

bool hl_agent_start(const char *root);
char *hl_agent_update(const char *request);
void hl_agent_free(char *response);

char *hl_agent_spaces(void);
void hl_agent_pause(bool paused);
bool hl_agent_reconnect(const char *workspace);
bool hl_agent_grant(const char *request);
bool hl_agent_can_dispatch(const char *workspace, bool isBrowser, uint64_t generation);
char *hl_agent_local_runtime(const char *request);
bool hl_agent_stdio(const char *root, const char *workspace);
bool hl_agent_tools_mode(const char *workspace, const char *folder);
void hl_agent_will_sleep(void);

// Import the I/O Kit function-style macros as constants Swift can use.
#include <IOKit/IOMessage.h>
static const uint32_t HLCanSystemSleep = kIOMessageCanSystemSleep;
static const uint32_t HLSystemWillSleep = kIOMessageSystemWillSleep;

char *hl_agent_access(const char *request);
