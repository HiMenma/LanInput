#ifndef LI_PASTEBOARD_DARWIN_H
#define LI_PASTEBOARD_DARWIN_H

#include <stddef.h>

// li_pasteboard_read reads the general pasteboard's string as UTF-8. It
// returns a malloc'd buffer the caller must free, or NULL when the pasteboard
// holds no text. *outLen receives the byte length.
char *li_pasteboard_read(size_t *outLen);

// li_pasteboard_write replaces the general pasteboard contents with the UTF-8
// bytes in data (explicit length, may contain NUL). Returns 1 on success.
int li_pasteboard_write(const char *data, size_t len);

#endif
