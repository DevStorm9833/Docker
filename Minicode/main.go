package main

import (
	"fmt"       // Package for formatted I/O - printing to console
	"log"       // Package for logging errors and fatal messages
	"os"        // Package for OS-level operations: env vars, files, process info
	"os/exec"   // Package for executing external commands
	"path/filepath" // Package for cross-platform path manipulation
	"strconv"   // Package for converting between strings and numeric types
	"syscall"   // Package for low-level system calls (Linux kernel interface)
)

// docker run image program and params
// go run main.go run <cmd> <params>
func main() {
	// os.Args is a slice of strings containing all command-line arguments
	// os.Args[0] is always the program name itself (e.g., "main.go" or compiled binary path)
	// os.Args[1] would be the first user-provided argument ("run" or "child")
	// We need at least 2 elements: program name + command ("run" or "child")
	if len(os.Args) < 2 {
		// log.Fatal prints the message and immediately exits the program with status 1
		log.Fatal("usage: go run main.go run <cmd> <params>")
	}

	// switch statement routes to the appropriate function based on first argument
	switch os.Args[1] {
	case "run":
		// "run" is the parent process that sets up namespaces and spawns the child
		run()
	case "child":
		// "child" is the process that actually runs inside the isolated namespaces
		child()
	default:
		// log.Fatalf is like log.Fatal but supports format strings (%q = quoted string)
		log.Fatalf("bad command: %q", os.Args[1])
	}
}

// run() is the PARENT process function.
// It creates a new child process with isolated Linux namespaces.
// The child process will re-execute this same binary but with "child" as the first argument.
func run() {
	// We need at least: program name + "run" + actual command to execute inside container
	// Example: go run main.go run /bin/sh
	// os.Args[0]="main.go", os.Args[1]="run", os.Args[2]="/bin/sh"
	if len(os.Args) < 3 {
		log.Fatal("usage: go run main.go run <cmd> <params>")
	}

	// fmt.Printf prints formatted output to stdout
	// os.Args[2:] creates a new slice from index 2 to the end (the command + its arguments)
	// os.Getpid() returns the process ID of the current process on the HOST
	fmt.Printf("Running %v as %d\n", os.Args[2:], os.Getpid())

	// exec.Command creates a new *exec.Cmd struct representing an external command to be executed
	// /proc/self/exe is a special symbolic link in Linux that always points to the currently running executable
	// This means we are RE-EXECUTING our own program, but with different arguments
	// append([]string{"child"}, os.Args[2:]...) creates a new slice:
	//   - First element: "child" (so main() routes to child())
	//   - Remaining elements: the actual command to run (e.g., "/bin/sh")
	// The ... (ellipsis) "spreads" the slice elements as individual arguments
	cmd := exec.Command("/proc/self/exe", append([]string{"child"}, os.Args[2:]...)...)

	// Connect the child process's standard input to the parent's standard input
	// This allows you to type commands into the container interactively
	cmd.Stdin = os.Stdin
	// Connect the child process's standard output to the parent's standard output
	// This allows container output to appear in your terminal
	cmd.Stdout = os.Stdout
	// Connect the child process's standard error to the parent's standard error
	// This allows container error messages to appear in your terminal
	cmd.Stderr = os.Stderr

	// SysProcAttr holds optional, operating system-specific attributes for the child process
	// This is where we configure Linux namespaces using the clone() system call
	cmd.SysProcAttr = &syscall.SysProcAttr{
		// Cloneflags are flags passed to the Linux clone() syscall
		// clone() is like fork() but allows creating the child in new namespaces
		// We use bitwise OR (|) to combine multiple namespace flags:
		//
		// CLONE_NEWUTS = Create a new UTS (Unix Timesharing System) namespace
		//   - Isolates hostname and domain name
		//   - The child can call sethostname() without affecting the host
		//
		// CLONE_NEWPID = Create a new PID (Process ID) namespace
		//   - The child process sees itself as PID 1 (init process)
		//   - Cannot see or interact with host processes
		//   - When the init process dies, all processes in the namespace are killed
		//
		// CLONE_NEWNS = Create a new Mount namespace
		//   - Isolates the set of filesystem mount points
		//   - Mounts/unmounts inside the namespace don't affect the host
		Cloneflags: syscall.CLONE_NEWUTS | syscall.CLONE_NEWPID | syscall.CLONE_NEWNS,

		// Unshareflags tells the parent process to also unshare certain namespaces
		// CLONE_NEWNS here ensures the parent also gets a new mount namespace
		// This prevents the child's mount operations from affecting the parent
		Unshareflags: syscall.CLONE_NEWNS,
	}

	// cmd.Run() starts the child process and BLOCKS until it completes
	// It combines Start() + Wait() into one call
	// If the child exits with an error, Run() returns that error
	if err := cmd.Run(); err != nil {
		log.Fatalf("run failed: %v", err)
	}
}

// child() is the process that runs INSIDE the isolated namespaces.
// It sets up the container environment (cgroups, hostname, chroot, proc mount)
// and then executes the user's actual command.
func child() {
	// Same validation: need program name + "child" + command to run
	if len(os.Args) < 3 {
		log.Fatal("usage: go run main.go child <cmd> <params>")
	}

	// os.Getpid() now returns 1 because of CLONE_NEWPID
	// Inside a PID namespace, the first process always gets PID 1
	fmt.Printf("Running %v as %d\n", os.Args[2:], os.Getpid())

	// cg() sets up cgroups (control groups) to limit resources
	// cgroups are a Linux kernel feature for resource management
	if err := cg(); err != nil {
		log.Fatalf("cgroup setup failed: %v", err)
	}

	// Sethostname changes the hostname of this process
	// Because of CLONE_NEWUTS, this only affects the UTS namespace we're in
	// The host's hostname remains unchanged
	// []byte("container") converts the string to a byte slice (required by the syscall)
	if err := syscall.Sethostname([]byte("container")); err != nil {
		log.Fatalf("sethostname failed: %v", err)
	}

	// os.Getenv reads an environment variable from the current process
	// ROOTFS should point to a directory containing a minimal Linux filesystem (rootfs)
	// Example: ROOTFS=./rootfs go run main.go run /bin/sh
	rootfs := os.Getenv("ROOTFS")

	// Only perform chroot if ROOTFS is set (non-empty string)
	if rootfs != "" {
		// Chroot changes the root directory of the calling process
		// After this call, "/" refers to the rootfs directory, not the host's /
		// The process cannot access files outside this directory tree
		// This is a key security feature for filesystem isolation
		if err := syscall.Chroot(rootfs); err != nil {
			log.Fatalf("chroot(%q) failed: %v", rootfs, err)
		}

		// Chdir changes the current working directory to "/"
		// This is CRITICAL: after chroot, we might still be in the old directory
		// (e.g., /home/user/project) which is now OUTSIDE the new root
		// Changing to "/" ensures we're inside the chroot jail
		if err := syscall.Chdir("/"); err != nil {
			log.Fatalf("chdir failed: %v", err)
		}
	}

	// Mount mounts a filesystem at a target directory
	// Parameters: (source, target, filesystemtype, mountflags, data)
	// "proc" as source is a pseudo-filesystem provided by the kernel
	// "proc" as target means mount at ./proc (relative to current dir, which is now /)
	// "proc" as filesystemtype means it's the proc filesystem
	// 0 = no special mount flags
	// "" = no additional mount data
	//
	// Why mount proc? Inside a PID namespace, /proc must reflect only that namespace's processes.
	// Without this, tools like `ps`, `top`, `htop` would show host processes.
	if err := syscall.Mount("proc", "proc", "proc", 0, ""); err != nil {
		log.Fatalf("mount proc failed: %v", err)
	}

	// defer schedules a function to run when child() returns (normal exit or panic)
	// This ensures cleanup happens even if the command fails
	defer func() {
		// Unmount removes the proc filesystem mount
		// "/proc" is the mount point to unmount
		// 0 = no special unmount flags
		if err := syscall.Unmount("/proc", 0); err != nil {
			// log.Printf prints a warning but doesn't exit (non-fatal)
			log.Printf("warning: failed to unmount /proc: %v", err)
		}
	}()

	// Create the actual command to run inside the container
	// os.Args[2] is the command (e.g., "/bin/sh")
	// os.Args[3:] is any additional arguments passed to that command
	cmd := exec.Command(os.Args[2], os.Args[3:]...)

	// Connect child's I/O to parent's terminal (same as in run())
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	// Run the user's command and wait for it to complete
	// This is the final step - the child process becomes the user's program
	if err := cmd.Run(); err != nil {
		log.Fatalf("child command failed: %v", err)
	}
}

// cg() sets up Linux cgroups v1 for resource limiting.
// cgroups (control groups) allow the kernel to limit and account for resource usage
// of a collection of processes.
func cg() error {
	// Base path for cgroups v1 filesystem
	// This is a pseudo-filesystem mounted at /sys/fs/cgroup by the system
	cgroups := "/sys/fs/cgroup/"

	// filepath.Join safely concatenates path components with the correct separator
	// (/ on Linux, \\ on Windows - though cgroups are Linux-only)
	// pids is the cgroup controller for limiting process count
	pids := filepath.Join(cgroups, "pids")

	// Our custom cgroup directory - all our container's processes will go here
	group := filepath.Join(pids, "mydocker")

	// os.Mkdir creates a directory with the given permissions
	// 0755 = owner can read/write/execute, group and others can read/execute
	// os.IsExist(err) checks if the error is because the directory already exists
	// We ignore "already exists" errors since we might have run before
	if err := os.Mkdir(group, 0755); err != nil && !os.IsExist(err) {
		return err
	}

	// Write "10\n" to pids.max - limits this cgroup to 10 processes maximum
	// os.WriteFile writes data to a file, creating it if needed
	// 0700 = only owner can read/write/execute
	// If the container tries to create an 11th process, the kernel will block it
	if err := os.WriteFile(filepath.Join(group, "pids.max"), []byte("10"), 0700); err != nil {
		return err
	}

	// Write the current process ID to cgroup.procs
	// This adds the current process (and all future child processes) to this cgroup
	// strconv.Itoa converts an integer to its string representation
	// os.Getpid() returns the current process ID (which is 1 inside the PID namespace)
	if err := os.WriteFile(filepath.Join(group, "cgroup.procs"), []byte(strconv.Itoa(os.Getpid())), 0700); err != nil {
		return err
	}

	// Write "1\n" to notify_on_release
	// When set to 1, the kernel automatically removes this cgroup directory
	// when the last process leaves it (container exits)
	// This prevents cgroup directory buildup from repeated runs
	if err := os.WriteFile(filepath.Join(group, "notify_on_release"), []byte("1"), 0700); err != nil {
		return err
	}

	// nil error means success
	return nil
}
