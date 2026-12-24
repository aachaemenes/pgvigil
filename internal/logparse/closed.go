package logparse

import "slices"

// ClosedWord reports whether a CLOSED-WORD slot's value stands on its kind's own list (F4 (b), S3.2): a slot of such
// a kind stores its value only then, else its type's token. Each list is read from its source at a named version:
//   - "backend type": miscinit.c's GetBackendTypeDesc at REL_13_STABLE to REL_18_STABLE, every version's names
//     together ('stats collector' is 13's and 14's; 'slotsync worker' and 'walsummarizer' 17's on; 'dead-end client
//     backend' and 'io worker' 18's, written there as gettext_noop("...")).
//   - "lock mode": lock.c's lock_mode_names, the same eight at 13 to 18.
//   - "checkpoint flag": xlog.c's LogCheckpointStart words at 13 to 18, without their leading space.
//   - "signal": glibc 2.39's descriptions (sysdeps/generic/siglist.h), as strsignal gives them.
//   - "os error": glibc 2.39's error texts (sysdeps/gnu/errlist.h), as strerror and the server's %m give them.
//   - "child process": postmaster.c's names of an ended child at REL_13_STABLE to REL_18_STABLE, the _("...") words
//     each version passes ('statistics collector process' 13's and 14's; 'slot sync worker process' and 'WAL
//     summarizer process' 17's on; 'untracked child process' and 'io worker' 18's), and from 18 on a backend's type
//     (GetBackendTypeDesc, the "backend type" list); a background worker's name is its own text and no word of it.
//   - "reserved role" and "reserved attribute": postinit.c's one word for each of the reserved slots' sentences at 16
//     to 18 (the role pg_use_reserved_connections, the attribute SUPERUSER), a literal at every call.
//
// A server built on another C library, or a glibc whose text differs, prints a text no list holds: its slot stores
// the token. Any other kind is no closed word.
func ClosedWord(kind, value string) bool {
	_, ok := closedWords[kind][value]
	return ok
}

var backendTypes = []string{"unknown process type", "not initialized", "archiver", "autovacuum launcher",
	"autovacuum worker", "client backend", "dead-end client backend", "background worker", "background writer",
	"checkpointer", "io worker", "logger", "slotsync worker", "standalone backend", "startup", "stats collector",
	"walreceiver", "walsender", "walsummarizer", "walwriter"}

var closedWords = map[string]map[string]struct{}{
	"backend type": wordSet(backendTypes...),
	"child process": wordSet(slices.Concat([]string{"archiver process", "autovacuum launcher process",
		"background writer process", "checkpointer process", "io worker", "server process", "slot sync worker process",
		"startup process", "statistics collector process", "system logger process", "untracked child process",
		"WAL receiver process", "WAL summarizer process", "WAL writer process"}, backendTypes)...),
	"reserved role":      wordSet("pg_use_reserved_connections"),
	"reserved attribute": wordSet("SUPERUSER"),
	"lock mode": wordSet("AccessShareLock", "RowShareLock", "RowExclusiveLock", "ShareUpdateExclusiveLock", "ShareLock",
		"ShareRowExclusiveLock", "ExclusiveLock", "AccessExclusiveLock"),
	"checkpoint flag": wordSet("shutdown", "end-of-recovery", "immediate", "force", "wait", "wal", "time", "flush-all"),
	"signal": wordSet("Hangup", "Interrupt", "Quit", "Illegal instruction", "Trace/breakpoint trap", "Aborted",
		"Floating point exception", "Killed", "Bus error", "Bad system call", "Segmentation fault", "Broken pipe",
		"Alarm clock", "Terminated", "Urgent I/O condition", "Stopped (signal)", "Stopped", "Continued", "Child exited",
		"Stopped (tty input)", "Stopped (tty output)", "I/O possible", "CPU time limit exceeded",
		"File size limit exceeded", "Virtual timer expired", "Profiling timer expired", "User defined signal 1",
		"User defined signal 2", "Window changed", "EMT trap", "Stack fault", "Power failure", "Information request",
		"Resource lost"),
	"os error": wordSet("Success", "Operation not permitted", "No such file or directory", "No such process",
		"Interrupted system call", "Input/output error", "No such device or address", "Argument list too long",
		"Exec format error", "Bad file descriptor", "No child processes", "Resource deadlock avoided",
		"Cannot allocate memory", "Permission denied", "Bad address", "Block device required",
		"Device or resource busy", "File exists", "Invalid cross-device link", "No such device", "Not a directory",
		"Is a directory", "Invalid argument", "Too many open files", "Too many open files in system",
		"Inappropriate ioctl for device", "Text file busy", "File too large", "No space left on device", "Illegal seek",
		"Read-only file system", "Too many links", "Broken pipe", "Numerical argument out of domain",
		"Numerical result out of range", "Resource temporarily unavailable", "Operation now in progress",
		"Operation already in progress", "Socket operation on non-socket", "Message too long",
		"Protocol wrong type for socket", "Protocol not available", "Protocol not supported",
		"Socket type not supported", "Operation not supported", "Protocol family not supported",
		"Address family not supported by protocol", "Address already in use", "Cannot assign requested address",
		"Network is down", "Network is unreachable", "Network dropped connection on reset",
		"Software caused connection abort", "Connection reset by peer", "No buffer space available",
		"Transport endpoint is already connected", "Transport endpoint is not connected", "Destination address required",
		"Cannot send after transport endpoint shutdown", "Too many references: cannot splice", "Connection timed out",
		"Connection refused", "Too many levels of symbolic links", "File name too long", "Host is down",
		"No route to host", "Directory not empty", "Too many users", "Disk quota exceeded", "Stale file handle",
		"Object is remote", "No locks available", "Function not implemented",
		"Invalid or incomplete multibyte or wide character", "Bad message", "Identifier removed", "Multihop attempted",
		"No data available", "Link has been severed", "No message of desired type", "Out of streams resources",
		"Device not a stream", "Value too large for defined data type", "Protocol error", "Timer expired",
		"Operation canceled", "Owner died", "State not recoverable", "Interrupted system call should be restarted",
		"Channel number out of range", "Level 2 not synchronized", "Level 3 halted", "Level 3 reset",
		"Link number out of range", "Protocol driver not attached", "No CSI structure available", "Level 2 halted",
		"Invalid exchange", "Invalid request descriptor", "Exchange full", "No anode", "Invalid request code",
		"Invalid slot", "Bad font file format", "Machine is not on the network", "Package not installed",
		"Advertise error", "Srmount error", "Communication error on send", "RFS specific error",
		"Name not unique on network", "File descriptor in bad state", "Remote address changed",
		"Can not access a needed shared library", "Accessing a corrupted shared library",
		".lib section in a.out corrupted", "Attempting to link in too many shared libraries",
		"Cannot exec a shared library directly", "Streams pipe error", "Structure needs cleaning",
		"Not a XENIX named type file", "No XENIX semaphores available", "Is a named type file", "Remote I/O error",
		"No medium found", "Wrong medium type", "Required key not available", "Key has expired", "Key has been revoked",
		"Key was rejected by service", "Operation not possible due to RF-kill", "Memory page has hardware error",
		"RPC struct is bad", "Inappropriate file type or format", "RPC bad procedure for program", "Authentication error",
		"Translator died", "RPC version wrong", "You really blew it this time", "Too many processes", "Gratuitous error",
		"Not supported", "RPC program version wrong", "Inappropriate operation for background process",
		"Computer bought the farm", "Operation would block", "Need authenticator", "?", "RPC program not available"),
}

func wordSet(words ...string) map[string]struct{} {
	m := make(map[string]struct{}, len(words))
	for _, w := range words {
		m[w] = struct{}{}
	}
	return m
}
