#include <errno.h>
#include <fcntl.h>
#include <signal.h>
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
    // Its own session, so that a restart of the Apple TV UI doesn't end it.
    setsid();
    signal(SIGHUP, SIG_DFL);
    int log = open("/var/log/wg-config-portal.log", O_WRONLY | O_CREAT | O_APPEND, 0600);
    if (log >= 0) {
        if (lseek(log, 0, SEEK_END) > 1024 * 1024)
            ftruncate(log, 0);
        dup2(log, 1);
        dup2(log, 2);
    }
    execve(arguments[0], arguments, environment);
    return errno == 0 ? 1 : errno;
}
