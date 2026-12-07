#include <errno.h>
#include <unistd.h>

int main(void) {
    char *const arguments[] = {
        "/usr/local/bin/wg-config-portal",
        "-listen",
        ":8765",
        0
    };
    char *const environment[] = {
        "PATH=/sbin:/bin:/usr/sbin:/usr/bin",
        "HOME=/var/root",
        0
    };

    if (geteuid() != 0 || setgid(0) != 0 || setuid(0) != 0)
        return 1;
    execve(arguments[0], arguments, environment);
    return errno == 0 ? 1 : errno;
}
