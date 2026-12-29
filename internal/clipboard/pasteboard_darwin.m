#import "pasteboard_darwin.h"
#import <AppKit/AppKit.h>
#import <stdlib.h>
#import <string.h>

char *li_pasteboard_read(size_t *outLen) {
    if (outLen != NULL) *outLen = 0;
    @autoreleasepool {
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        NSString *s = [pb stringForType:NSPasteboardTypeString];
        if (s == nil) return NULL;
        NSData *data = [s dataUsingEncoding:NSUTF8StringEncoding];
        if (data == nil) return NULL;
        size_t n = [data length];
        char *buf = (char *)malloc(n > 0 ? n : 1);
        if (buf == NULL) return NULL;
        if (n > 0) memcpy(buf, [data bytes], n);
        if (outLen != NULL) *outLen = n;
        return buf;
    }
}

int li_pasteboard_write(const char *data, size_t len) {
    @autoreleasepool {
        NSString *s = [[NSString alloc] initWithBytes:data length:len encoding:NSUTF8StringEncoding];
        if (s == nil) return 0;
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        [pb clearContents];
        BOOL ok = [pb setString:s forType:NSPasteboardTypeString];
        [s release];
        return ok ? 1 : 0;
    }
}
