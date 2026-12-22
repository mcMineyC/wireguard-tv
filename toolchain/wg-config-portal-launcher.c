#include <errno.h>
#include <fcntl.h>
#include <signal.h>
#include <spawn.h>
#include <stdlib.h>
#include <unistd.h>

int posix_spawnattr_setprocesstype_np(posix_spawnattr_t *, const int);
#define PROCESS_TYPE_APP 0x100      // POSIX_SPAWN_PROC_TYPE_APP_DEFAULT

int main(int argc, char **argv) {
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

    int startedByRoot = getuid() == 0;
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
    // Run at an app's priority. Otherwise it is inherited from the starter: with sshd that is the lowest there is, and
    // everything else on the single core goes before the tunnel. wireguard-go inherits it from the portal.
    // An argument overrides the type, for measurements (300: daemon, 500: background).
    int type = argc > 1 && startedByRoot ? (int)strtol(argv[1], 0, 16) : PROCESS_TYPE_APP;
    posix_spawnattr_t attributes;
    if (posix_spawnattr_init(&attributes) == 0) {
        posix_spawnattr_setprocesstype_np(&attributes, type);
        posix_spawnattr_setflags(&attributes, POSIX_SPAWN_SETEXEC);     // become it, like execve
        posix_spawn(0, arguments[0], 0, &attributes, arguments, environment);
    }
    execve(arguments[0], arguments, environment);
    return errno == 0 ? 1 : errno;
}
