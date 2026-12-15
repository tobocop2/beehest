//go:build linux && (amd64 || arm64)

package landlock

import (
	"fmt"
	"runtime"
	"slices"
	"unsafe"

	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

// The offsets of the fields of struct seccomp_data that the filter reads. The arguments are 64-bit; the low words of the domain, the type and the protocol
// of socket(2) are at offsets 16, 24 and 32 on the little-endian processors that beehest builds for. The kernel reads each as a 32-bit integer.
const (
	offsetNumber   = 0
	offsetArch     = 4
	offsetDomain   = 16
	offsetType     = 24
	offsetProtocol = 32
	// x32Flag is set in the system call number of the x32 interface of an amd64 kernel. A kernel that has no x32 interface never sees it.
	x32Flag = 0x40000000
	// domainLocal is AF_UNIX. Below ABI 9 the filter tests bit 0 of the domain, so it also refuses the other odd address families (AF_KEY, AF_PACKET and a
	// few that no program uses).
	domainLocal = 1
	// typeMask keeps the socket type of the type argument and drops SOCK_NONBLOCK and SOCK_CLOEXEC, as the kernel does.
	typeMask = 0xf
	// wordSize is the size in bytes of the word that the filter loads.
	wordSize = 4
	// refused, foreignCall and allowed are the answers of the filter: EPERM for a refused call, ENOSYS for a call of another interface, and the call itself.
	refused     = unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)
	foreignCall = unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)
	allowed     = unix.SECCOMP_RET_ALLOW
)

// newKernel returns the seccomp interface of this machine. A test builds a filterKernel with its own functions.
func newKernel() filterKernel { return filterKernel{assemble: bpf.Assemble, call: rawCall} }

// filterKernel is what the socket filter asks of the system: the assembler of the program and a system call. The call returns the value of the system call
// and its error.
type filterKernel struct {
	assemble func([]bpf.Instruction) ([]bpf.RawInstruction, error)
	call     func(number, a, b uintptr, c unsafe.Pointer) (uintptr, error)
}

func rawCall(number, a, b uintptr, c unsafe.Pointer) (uintptr, error) {
	result, _, errno := unix.Syscall(number, a, b, uintptr(c))
	if errno != 0 {
		return result, errno
	}

	return result, nil
}

// socketProgram is the filter for a kernel at Landlock ABI abi. It refuses every call of another interface than the native one, io_uring_setup, and the
// sockets of socketFamilies and internetSockets. It allows everything else.
func socketProgram(abi int) []bpf.Instruction {
	return slices.Concat(callProgram(), socketFamilies(abi), internetSockets())
}

// callProgram refuses every system call of another interface than the native one of this machine (a 32-bit program on a 64-bit kernel, the x32
// interface), since the rest of the filter only knows the native numbers, and io_uring_setup(2), since an io_uring can open a socket without a socket(2)
// call. It allows every other call but socket(2), and loads the domain of a socket(2) call.
func callProgram() []bpf.Instruction {
	return slices.Concat(
		[]bpf.Instruction{bpf.LoadAbsolute{Off: offsetArch, Size: wordSize}},
		returnUnless(foreignCall, auditArch),
		[]bpf.Instruction{
			bpf.LoadAbsolute{Off: offsetNumber, Size: wordSize},
			bpf.JumpIf{Cond: bpf.JumpLessThan, Val: x32Flag, SkipTrue: 1},
			bpf.RetConstant{Val: foreignCall},
		},
		returnWhen(refused, unix.SYS_IO_URING_SETUP),
		returnUnless(allowed, unix.SYS_SOCKET),
		[]bpf.Instruction{bpf.LoadAbsolute{Off: offsetDomain, Size: wordSize}},
	)
}

// socketFamilies decides socket(2) by its loaded domain. It refuses AF_SMC and AF_RDS, whose sockets carry TCP that Landlock does not see, and below ABI 9,
// where the kernel does not govern unix sockets, every odd family, AF_UNIX among them. It allows every other family but AF_INET and AF_INET6.
func socketFamilies(abi int) []bpf.Instruction {
	refusedFamilies := returnWhen(refused, unix.AF_SMC, unix.AF_RDS)
	if abi < unixABI {
		refusedFamilies = []bpf.Instruction{bpf.JumpIf{Cond: bpf.JumpBitsNotSet, Val: domainLocal, SkipTrue: 1}, bpf.RetConstant{Val: refused}}
	}

	return append(refusedFamilies, returnUnless(allowed, unix.AF_INET, unix.AF_INET6)...)
}

// internetSockets decides socket(2) for AF_INET and AF_INET6 by type and protocol. Landlock's TCP rules cover only a stream socket of protocol 0 or
// IPPROTO_TCP, so it refuses a stream socket of any other protocol (MPTCP, SCTP, SMC) and every SOCK_SEQPACKET, SOCK_DCCP, SOCK_RDM and SOCK_PACKET socket.
// Datagram and raw sockets pass.
func internetSockets() []bpf.Instruction {
	return slices.Concat(
		[]bpf.Instruction{bpf.LoadAbsolute{Off: offsetType, Size: wordSize}, bpf.ALUOpConstant{Op: bpf.ALUOpAnd, Val: typeMask}},
		returnWhen(refused, unix.SOCK_SEQPACKET, unix.SOCK_DCCP, unix.SOCK_RDM, unix.SOCK_PACKET),
		returnUnless(allowed, unix.SOCK_STREAM),
		[]bpf.Instruction{bpf.LoadAbsolute{Off: offsetProtocol, Size: wordSize}},
		returnWhen(allowed, 0, unix.IPPROTO_TCP),
		[]bpf.Instruction{bpf.RetConstant{Val: refused}},
	)
}

// returnWhen returns the instructions that return answer when the loaded word is one of values, and otherwise go on after them.
func returnWhen(answer uint32, values ...uint32) []bpf.Instruction {
	block := []bpf.Instruction{bpf.RetConstant{Val: answer}}

	toAnswer, pastAnswer := uint8(0), uint8(1)
	for _, value := range slices.Backward(values) {
		block = slices.Insert(block, 0, bpf.Instruction(bpf.JumpIf{Cond: bpf.JumpEqual, Val: value, SkipTrue: toAnswer, SkipFalse: pastAnswer}))
		toAnswer, pastAnswer = toAnswer+1, 0
	}

	return block
}

// returnUnless returns the instructions that return answer when the loaded word is none of values, and otherwise go on after them.
func returnUnless(answer uint32, values ...uint32) []bpf.Instruction {
	block := []bpf.Instruction{bpf.RetConstant{Val: answer}}

	pastAnswer := uint8(1)
	for _, value := range slices.Backward(values) {
		block = slices.Insert(block, 0, bpf.Instruction(bpf.JumpIf{Cond: bpf.JumpEqual, Val: value, SkipTrue: pastAnswer}))
		pastAnswer++
	}

	return block
}

// install loads the filter for Landlock ABI abi into every thread of this process, and into the children of the process. The kernel needs no_new_privs for
// that. no_new_privs is an attribute of one thread, and the load fails with EACCES on a thread that lacks it, so install keeps its goroutine on one thread
// for both calls.
func (k filterKernel) install(abi int) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	return k.load(abi)
}

// load sets no_new_privs and then loads the filter. The caller keeps the goroutine on one thread.
func (k filterKernel) load(abi int) error {
	raw, err := k.assemble(socketProgram(abi))
	if err != nil {
		return fmt.Errorf("assemble the socket filter: %w", err)
	}

	if _, err := k.call(unix.SYS_PRCTL, unix.PR_SET_NO_NEW_PRIVS, 1, nil); err != nil {
		return fmt.Errorf("set no_new_privs for the socket filter: %w", err)
	}

	filter := sockFilters(raw)
	program := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]} //nolint:gosec // the program has about thirty instructions

	failedThread, err := k.call(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, unsafe.Pointer(&program)) //nolint:gosec // the call reads the program at once
	runtime.KeepAlive(filter)

	return checkSync(failedThread, err)
}

// checkSync turns the answer of the filter load into an error. With the sync flag, the kernel answers a partial sync with the id of the thread that could not
// take the filter and no error number.
func checkSync(failedThread uintptr, err error) error {
	if err != nil {
		return fmt.Errorf("load the socket filter: %w", err)
	}

	if failedThread != 0 {
		return fmt.Errorf("load the socket filter: thread %d did not take it", failedThread)
	}

	return nil
}

// sockFilters converts the assembled instructions to the form of the kernel.
func sockFilters(raw []bpf.RawInstruction) []unix.SockFilter {
	filter := make([]unix.SockFilter, len(raw))
	for i, instruction := range raw {
		filter[i] = unix.SockFilter{Code: instruction.Op, Jt: instruction.Jt, Jf: instruction.Jf, K: instruction.K}
	}

	return filter
}
