#include <CoreFoundation/CoreFoundation.h>
#include <dispatch/dispatch.h>
#include <stdbool.h>

int skid_setup_request(const char *name, double timeout) {
    CFStringRef identity = CFStringCreateWithCString(NULL, name, kCFStringEncodingUTF8);
    CFMessagePortRef port = CFMessagePortCreateRemote(NULL, identity);
    CFRelease(identity);
    if (port == NULL) return 0;
    // Core Foundation budgets enqueue and reply separately. The sender waits
    // once on the shared deadline and never resends an admitted request.
    dispatch_group_t request = dispatch_group_create();
    __block bool shown = false;
    dispatch_group_async(request, dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
        CFDataRef reply = NULL;
        SInt32 status = CFMessagePortSendRequest(port, 1, NULL, timeout, timeout, kCFRunLoopDefaultMode, &reply);
        shown = status == kCFMessagePortSuccess && reply != NULL &&
            CFDataGetLength(reply) == 1 && *CFDataGetBytePtr(reply) == 1;
        if (reply != NULL) CFRelease(reply);
        CFRelease(port);
    });
    dispatch_time_t deadline = dispatch_time(DISPATCH_TIME_NOW, (int64_t)(timeout * NSEC_PER_SEC));
    bool acknowledged = dispatch_group_wait(request, deadline) == 0 && shown;
    dispatch_release(request);
    return acknowledged;
}
