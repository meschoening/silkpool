#include "textflag.h"

// The addresses of libSystem's functions that attrlist_darwin.go calls, as
// golang.org/x/sys/unix has its own.

TEXT libc_getattrlist_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_getattrlist(SB)
GLOBL	·libc_getattrlist_trampoline_addr(SB), RODATA, $8
DATA	·libc_getattrlist_trampoline_addr(SB)/8, $libc_getattrlist_trampoline<>(SB)

TEXT libc_fgetattrlist_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_fgetattrlist(SB)
GLOBL	·libc_fgetattrlist_trampoline_addr(SB), RODATA, $8
DATA	·libc_fgetattrlist_trampoline_addr(SB)/8, $libc_fgetattrlist_trampoline<>(SB)

TEXT libc_fsetattrlist_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_fsetattrlist(SB)
GLOBL	·libc_fsetattrlist_trampoline_addr(SB), RODATA, $8
DATA	·libc_fsetattrlist_trampoline_addr(SB)/8, $libc_fsetattrlist_trampoline<>(SB)
