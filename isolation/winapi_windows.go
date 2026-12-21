package isolation

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"syscall"
	"unsafe"
)

var (
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	user32   = syscall.NewLazyDLL("user32.dll")

	procLogonUserW               = advapi32.NewProc("LogonUserW")
	procDuplicateToken           = advapi32.NewProc("DuplicateToken")
	procGetFileSecurityW         = advapi32.NewProc("GetFileSecurityW")
	procAccessCheck              = advapi32.NewProc("AccessCheck")
	procLookupPrivilegeNameW     = advapi32.NewProc("LookupPrivilegeNameW")
	procCredWriteW               = advapi32.NewProc("CredWriteW")
	procCredReadW                = advapi32.NewProc("CredReadW")
	procCredDeleteW              = advapi32.NewProc("CredDeleteW")
	procCredFree                 = advapi32.NewProc("CredFree")
	procCreateProcessWithLogonW  = advapi32.NewProc("CreateProcessWithLogonW")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procResumeThread             = kernel32.NewProc("ResumeThread")
	procSetHandleInformation     = kernel32.NewProc("SetHandleInformation")
	procLocalFree                = kernel32.NewProc("LocalFree")
	procGetFinalPathNameByHandle = kernel32.NewProc("GetFinalPathNameByHandleW")
	procDescriptorFromString     = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procCreateWindowStationW     = user32.NewProc("CreateWindowStationW")
	procGetProcessWindowStation  = user32.NewProc("GetProcessWindowStation")
	procSetProcessWindowStation  = user32.NewProc("SetProcessWindowStation")
	procCreateDesktopW           = user32.NewProc("CreateDesktopW")
	procSetUserObjectSecurity    = user32.NewProc("SetUserObjectSecurity")
	procGetUserObjectSecurity    = user32.NewProc("GetUserObjectSecurity")
	procDescriptorToString       = advapi32.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW")
	procGetUserObjectInformation = user32.NewProc("GetUserObjectInformationW")
)

const (
	errorNotFound      = syscall.Errno(1168)
	errorLogonFailure  = syscall.Errno(1326)
	credTypeGeneric    = 1
	credPersistMachine = 2
	// An interactive logon, the kind the launcher's process gets, so the groups match.
	logonInteractive = 2
)

type credential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        syscall.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

// credentialTarget names the account's password in the user's credential store.
func credentialTarget(account string) string { return "adanext-ada:isolation:" + account }

// StorePassword keeps the account's password in the credential store of the user running Ada.
func StorePassword(account, password string) error {
	if !accountName.MatchString(account) {
		return fmt.Errorf("%q is not an account name", account)
	}
	if password == "" || strings.ContainsRune(password, 0) {
		return fmt.Errorf("the password is empty")
	}
	target, err := syscall.UTF16PtrFromString(credentialTarget(account))
	if err != nil {
		return err
	}
	user, err := syscall.UTF16PtrFromString(account)
	if err != nil {
		return err
	}
	blob := []byte(password)
	c := credential{Type: credTypeGeneric, TargetName: target, CredentialBlobSize: uint32(len(blob)),
		CredentialBlob: &blob[0], Persist: credPersistMachine, UserName: user}
	if r, _, err := procCredWriteW.Call(uintptr(unsafe.Pointer(&c)), 0); r == 0 {
		return fmt.Errorf("keep the password for %s: %w", account, err)
	}
	return nil
}

// ForgetPassword removes the account's password from the credential store; none there is no error.
func ForgetPassword(account string) error {
	if !accountName.MatchString(account) {
		return fmt.Errorf("%q is not an account name", account)
	}
	target, err := syscall.UTF16PtrFromString(credentialTarget(account))
	if err != nil {
		return err
	}
	if r, _, err := procCredDeleteW.Call(uintptr(unsafe.Pointer(target)), credTypeGeneric, 0); r == 0 && !errors.Is(err, errorNotFound) {
		return fmt.Errorf("forget the password for %s: %w", account, err)
	}
	return nil
}

func readPassword(account string) (string, error) {
	target, err := syscall.UTF16PtrFromString(credentialTarget(account))
	if err != nil {
		return "", err
	}
	var got *credential
	if r, _, err := procCredReadW.Call(uintptr(unsafe.Pointer(target)), credTypeGeneric, 0, uintptr(unsafe.Pointer(&got))); r == 0 {
		if errors.Is(err, errorNotFound) {
			return "", fmt.Errorf("no password is kept for the account %s; run `ada isolation password %s` once", account, account)
		}
		return "", fmt.Errorf("read the password for %s: %w", account, err)
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(got)))
	if got.CredentialBlobSize == 0 {
		return "", fmt.Errorf("the password kept for the account %s is empty", account)
	}
	return string(unsafe.Slice(got.CredentialBlob, got.CredentialBlobSize)), nil
}

// token is the account logged on: what Windows itself would let its processes do.
type token struct {
	primary, client syscall.Handle
}

// logon logs the local account on, as the launcher will, without starting anything.
func logon(account, password string) (*token, error) {
	name, err := syscall.UTF16PtrFromString(account)
	if err != nil {
		return nil, err
	}
	local, _ := syscall.UTF16PtrFromString(".")
	secret, err := syscall.UTF16PtrFromString(password)
	if err != nil {
		return nil, err
	}
	var t token
	if r, _, err := procLogonUserW.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(local)), uintptr(unsafe.Pointer(secret)),
		logonInteractive, 0, uintptr(unsafe.Pointer(&t.primary))); r == 0 {
		if errors.Is(err, errorLogonFailure) {
			return nil, fmt.Errorf("the account %s does not exist or the password kept for it is wrong; run `ada isolation password %s`", account, account)
		}
		return nil, fmt.Errorf("log on as the account %s: %w", account, err)
	}
	// An access check wants a token that stands for a client; 1 only identifies, it cannot act.
	if r, _, err := procDuplicateToken.Call(uintptr(t.primary), 1, uintptr(unsafe.Pointer(&t.client))); r == 0 {
		syscall.CloseHandle(t.primary)
		return nil, fmt.Errorf("log on as the account %s: %w", account, err)
	}
	return &t, nil
}

func (t *token) Close() {
	syscall.CloseHandle(t.client)
	syscall.CloseHandle(t.primary)
}

// finalPath asks Windows where path leads once every link, junction and mounted folder on the way
// is followed: the file's own drive path.
func finalPath(path string) (string, error) {
	name, err := syscall.UTF16PtrFromString(longPath(path))
	if err != nil {
		return "", err
	}
	// No access asked for, only the name; the flag lets a folder be opened too.
	const backupSemantics = 0x02000000
	h, err := syscall.CreateFile(name, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil,
		syscall.OPEN_EXISTING, backupSemantics, 0)
	if err != nil {
		return "", &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, 512)
	for {
		n, _, err := procGetFinalPathNameByHandle.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0)
		if n == 0 {
			return "", &os.PathError{Op: "resolve", Path: path, Err: err}
		}
		if int(n) < len(buf) {
			break
		}
		buf = make([]uint16, n+1)
	}
	final := syscall.UTF16ToString(buf)
	switch {
	case strings.HasPrefix(final, `\\?\UNC\`):
		return `\\` + final[8:], nil
	case strings.HasPrefix(final, `\\?\`) && len(final) > 6 && final[5] == ':':
		return final[4:], nil
	}
	return "", fmt.Errorf("%s leads to %s, which has no drive path", path, final)
}

// longPath lets the security calls take paths past the old 260-character limit.
func longPath(path string) string {
	if len(path) < 240 || strings.HasPrefix(path, `\\?\`) {
		return path
	}
	if strings.HasPrefix(path, `\\`) {
		return `\\?\UNC\` + path[2:]
	}
	return `\\?\` + path
}

// mask is every right Windows grants the account on path, from its owner, its access list and the
// account's groups together; 0 when it grants none.
func (t *token) mask(path string) (uint32, error) {
	name, err := syscall.UTF16PtrFromString(longPath(path))
	if err != nil {
		return 0, err
	}
	const ownerGroupAndList = 1 | 2 | 4
	var need uint32
	procGetFileSecurityW.Call(uintptr(unsafe.Pointer(name)), ownerGroupAndList, 0, 0, uintptr(unsafe.Pointer(&need)))
	if need == 0 {
		// The second call says why.
		need = 1
	}
	descriptor := make([]byte, need)
	if r, _, err := procGetFileSecurityW.Call(uintptr(unsafe.Pointer(name)), ownerGroupAndList,
		uintptr(unsafe.Pointer(&descriptor[0])), uintptr(need), uintptr(unsafe.Pointer(&need))); r == 0 {
		return 0, fmt.Errorf("read who may use %s: %w", path, err)
	}
	// What the generic rights mean for a file: read, write, execute, all.
	mapping := [4]uint32{0x120089, 0x120116, 0x1200A0, 0x1F01FF}
	var privileges [16]uint32
	size := uint32(unsafe.Sizeof(privileges))
	var granted uint32
	var ok int32
	const maximumAllowed = 0x02000000
	if r, _, err := procAccessCheck.Call(uintptr(unsafe.Pointer(&descriptor[0])), uintptr(t.client), maximumAllowed,
		uintptr(unsafe.Pointer(&mapping)), uintptr(unsafe.Pointer(&privileges)), uintptr(unsafe.Pointer(&size)),
		uintptr(unsafe.Pointer(&granted)), uintptr(unsafe.Pointer(&ok))); r == 0 {
		return 0, fmt.Errorf("check what the account may do with %s: %w", path, err)
	}
	if ok == 0 {
		return 0, nil
	}
	return granted, nil
}

// user is the account's security identifier.
func (t *token) user() (string, error) { return tokenUser(syscall.Token(t.primary)) }

func tokenUser(t syscall.Token) (string, error) {
	u, err := t.GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String()
}

// groups are the security identifiers of every group in the token, also those it holds only to be
// refused by, as an administrator's are until it elevates.
func (t *token) groups() ([]string, error) {
	const tokenGroups = 2
	var need uint32
	syscall.GetTokenInformation(syscall.Token(t.primary), tokenGroups, nil, 0, &need)
	if need == 0 {
		return nil, fmt.Errorf("read the account's groups")
	}
	// Whole words, so the pointers inside are aligned.
	buf := make([]uintptr, (uintptr(need)+unsafe.Sizeof(uintptr(0))-1)/unsafe.Sizeof(uintptr(0)))
	if err := syscall.GetTokenInformation(syscall.Token(t.primary), tokenGroups, (*byte)(unsafe.Pointer(&buf[0])), need, &need); err != nil {
		return nil, fmt.Errorf("read the account's groups: %w", err)
	}
	list := (*struct {
		count  uint32
		groups [1]syscall.SIDAndAttributes
	})(unsafe.Pointer(&buf[0]))
	var all []string
	for _, g := range unsafe.Slice(&list.groups[0], list.count) {
		sid, err := g.Sid.String()
		if err != nil {
			return nil, err
		}
		all = append(all, sid)
	}
	return all, nil
}

// privileges names every privilege in the token, switched on or not.
func (t *token) privileges() ([]string, error) {
	const tokenPrivileges = 3
	var need uint32
	syscall.GetTokenInformation(syscall.Token(t.primary), tokenPrivileges, nil, 0, &need)
	if need == 0 {
		return nil, fmt.Errorf("read the account's privileges")
	}
	buf := make([]uint32, (need+3)/4)
	if err := syscall.GetTokenInformation(syscall.Token(t.primary), tokenPrivileges, (*byte)(unsafe.Pointer(&buf[0])), need, &need); err != nil {
		return nil, fmt.Errorf("read the account's privileges: %w", err)
	}
	// A count, then for each privilege its two-word identifier and one word of attributes.
	var all []string
	for i := range buf[0] {
		id := &buf[1+3*i]
		var name [128]uint16
		size := uint32(len(name))
		if r, _, err := procLookupPrivilegeNameW.Call(0, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
			return nil, fmt.Errorf("read the account's privileges: %w", err)
		}
		all = append(all, syscall.UTF16ToString(name[:]))
	}
	return all, nil
}

// limited reports a logon Windows filtered: the account holds groups or privileges that this
// token leaves out and an elevation gives back, so neither list above shows what it can reach.
func (t *token) limited() (bool, error) {
	const elevationType, limitedType = 18, 3
	var kind, size uint32
	if err := syscall.GetTokenInformation(syscall.Token(t.primary), elevationType, (*byte)(unsafe.Pointer(&kind)), 4, &size); err != nil {
		return false, fmt.Errorf("read how the account was logged on: %w", err)
	}
	return kind == limitedType, nil
}

// currentUser is the security identifier of the user running Ada.
func currentUser() (string, error) {
	t, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer t.Close()
	return tokenUser(t)
}

type jobBasicLimits struct {
	perProcessUserTimeLimit int64
	perJobUserTimeLimit     int64
	limitFlags              uint32
	minimumWorkingSetSize   uintptr
	maximumWorkingSetSize   uintptr
	activeProcessLimit      uint32
	affinity                uintptr
	priorityClass           uint32
	schedulingClass         uint32
}

type jobExtendedLimits struct {
	basic jobBasicLimits
	// Windows aligns the I/O counters to eight bytes on 32-bit targets.
	_                     [8 - unsafe.Sizeof(uintptr(0))]byte
	ioCounters            [6]uint64
	processMemoryLimit    uintptr
	jobMemoryLimit        uintptr
	peakProcessMemoryUsed uintptr
	peakJobMemoryUsed     uintptr
}

// privateDesktop makes a desktop that only the account, the user and the system may use, on the
// logon session's own window station away from the user's screen, and returns their name for a new process and the handles that keep them. On
// the user's own desktop the account's programs could read the clipboard and the screen and type
// into the user's windows.
func privateDesktop(accountSID, ownSID string) (name string, handles []uintptr, err error) {
	sddl, err := syscall.UTF16PtrFromString("D:(A;;GA;;;" + accountSID + ")(A;;GA;;;" + ownSID + ")(A;;GA;;;SY)")
	if err != nil {
		return "", nil, err
	}
	var descriptor uintptr
	if r, _, err := procDescriptorFromString.Call(uintptr(unsafe.Pointer(sddl)), 1, uintptr(unsafe.Pointer(&descriptor)), 0); r == 0 {
		return "", nil, fmt.Errorf("describe who may use the account's desktop: %w", err)
	}
	defer procLocalFree.Call(descriptor)
	sa := syscall.SecurityAttributes{SecurityDescriptor: descriptor}
	sa.Length = uint32(unsafe.Sizeof(sa))
	// No name: only an administrator may name one. Windows names it after this logon session.
	const stationAll = 0x000F037F
	station, _, err := procCreateWindowStationW.Call(0, 0, stationAll, uintptr(unsafe.Pointer(&sa)))
	if station == 0 {
		return "", nil, fmt.Errorf("create a window station for the account: %w", err)
	}
	handles = append(handles, station)
	// With no name it is the one station of this logon session: another job's, or this process's
	// own where Ada runs without a desktop. Then it keeps its access list, and the account is added.
	if err := letIn(station, accountSID); err != nil {
		return "", handles, fmt.Errorf("let the account into its window station: %w", err)
	}
	var stationName [256]uint16
	var need uint32
	const objectName = 2
	if r, _, err := procGetUserObjectInformation.Call(station, objectName, uintptr(unsafe.Pointer(&stationName[0])), unsafe.Sizeof(stationName), uintptr(unsafe.Pointer(&need))); r == 0 {
		return "", handles, fmt.Errorf("name the account's window station: %w", err)
	}
	own, _, err := procGetProcessWindowStation.Call()
	if own == 0 {
		return "", handles, fmt.Errorf("find this process's window station: %w", err)
	}
	// A desktop is made in the process's current window station.
	if r, _, err := procSetProcessWindowStation.Call(station); r == 0 {
		return "", handles, fmt.Errorf("enter the account's window station: %w", err)
	}
	desktopName := fmt.Sprintf("ada-%d", os.Getpid())
	desktopPtr, _ := syscall.UTF16PtrFromString(desktopName)
	const genericAll = 0x10000000
	desktop, _, derr := procCreateDesktopW.Call(uintptr(unsafe.Pointer(desktopPtr)), 0, 0, 0, genericAll, uintptr(unsafe.Pointer(&sa)))
	procSetProcessWindowStation.Call(own)
	if desktop == 0 {
		return "", handles, fmt.Errorf("create a desktop for the account: %w", derr)
	}
	handles = append(handles, desktop)
	// One this process already made, for another account's job, is opened as it is.
	if err := letIn(desktop, accountSID); err != nil {
		return "", handles, fmt.Errorf("let the account onto its desktop: %w", err)
	}
	return syscall.UTF16ToString(stationName[:]) + `\` + desktopName, handles, nil
}

// accessList reads a window station's or desktop's access list as text.
func accessList(object uintptr) (string, error) {
	which := uint32(4)
	var need uint32
	procGetUserObjectSecurity.Call(object, uintptr(unsafe.Pointer(&which)), 0, 0, uintptr(unsafe.Pointer(&need)))
	if need == 0 {
		need = 1
	}
	current := make([]byte, need)
	if r, _, err := procGetUserObjectSecurity.Call(object, uintptr(unsafe.Pointer(&which)), uintptr(unsafe.Pointer(&current[0])), uintptr(need), uintptr(unsafe.Pointer(&need))); r == 0 {
		return "", err
	}
	var text *uint16
	if r, _, err := procDescriptorToString.Call(uintptr(unsafe.Pointer(&current[0])), 1, uintptr(which), uintptr(unsafe.Pointer(&text)), 0); r == 0 {
		return "", err
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(text)))
	return utf16String(text), nil
}

var entryFor = regexp.MustCompile(`;([^;()]+)\)`)

// entriesFor counts the entries of list that name sid. Windows writes a well-known account by a
// short name of two letters, as it does the built-in administrator, so names are compared as SIDs.
func entriesFor(list, sid string) int {
	n := 0
	for _, m := range entryFor.FindAllStringSubmatch(list, -1) {
		named := m[1]
		if s, err := syscall.StringToSid(named); err == nil {
			if text, err := s.String(); err == nil {
				named = text
			}
		}
		if strings.EqualFold(named, sid) {
			n++
		}
	}
	return n
}

// withEntry returns list with full access for sid added, and false when list already names sid
// (Windows stores the rights spelled out, and an entry that refuses sid is left to refuse) or has
// no entries to add to, as one open to everyone has.
func withEntry(list, sid string) (string, bool) {
	if !strings.HasPrefix(list, "D:") || strings.Contains(list, "NO_ACCESS_CONTROL") || entriesFor(list, sid) > 0 {
		return list, false
	}
	return list + "(A;;GA;;;" + sid + ")", true
}

// letIn adds the account to a window station's or desktop's access list when it is not there yet,
// leaving every other entry as it was.
func letIn(object uintptr, accountSID string) error {
	list, err := accessList(object)
	if err != nil {
		return err
	}
	list, changed := withEntry(list, accountSID)
	if !changed {
		return nil
	}
	return setAccessList(object, list)
}

// setAccessList gives a window station or desktop the access list that text describes.
func setAccessList(object uintptr, text string) error {
	list, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	var descriptor uintptr
	if r, _, err := procDescriptorFromString.Call(uintptr(unsafe.Pointer(list)), 1, uintptr(unsafe.Pointer(&descriptor)), 0); r == 0 {
		return err
	}
	defer procLocalFree.Call(descriptor)
	which := uint32(4)
	if r, _, err := procSetUserObjectSecurity.Call(object, uintptr(unsafe.Pointer(&which)), descriptor); r == 0 {
		return err
	}
	return nil
}

// utf16String reads a NUL-ended string Windows allocated.
func utf16String(p *uint16) string {
	if p == nil {
		return ""
	}
	n := 0
	for *(*uint16)(unsafe.Add(unsafe.Pointer(p), 2*n)) != 0 {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice(p, n))
}

// launchFailed is the launcher's own exit code, as the gate's is for a command it could not run.
const launchFailed = 126

// RunAs is the launcher: it starts argv as the account with the password kept for it, in the
// current folder, with this process's standard input and output, on a desktop of its own, inside a
// job that ends the whole tree when the launcher ends. args are the account, "--" and the command; the result is the
// command's exit code.
func RunAs(args []string) int {
	code, err := runAs(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ada %s: %v\n", RunAsCommand, err)
		return launchFailed
	}
	return code
}

// lineLimit is the longest command line the logon call takes, with its ending zero.
const lineLimit = 1024

func runAs(args []string) (int, error) {
	if len(args) < 3 || args[1] != "--" || !accountName.MatchString(args[0]) {
		return 0, fmt.Errorf("usage: ACCOUNT -- PROGRAM [ARGUMENT...]")
	}
	account, argv := args[0], args[2:]
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = syscall.EscapeArg(a)
	}
	line, err := syscall.UTF16FromString(strings.Join(parts, " "))
	if err != nil {
		return 0, err
	}
	if len(line) > lineLimit {
		return 0, fmt.Errorf("the command is %d characters with the gate's own, and Windows starts at most %d as another account; put the work in a script file and run that", len(line)-1, lineLimit-1)
	}
	password, err := readPassword(account)
	if err != nil {
		return 0, err
	}
	dir, err := os.Getwd()
	if err != nil {
		return 0, err
	}
	name, _ := syscall.UTF16PtrFromString(account)
	local, _ := syscall.UTF16PtrFromString(".")
	secret, err := syscall.UTF16PtrFromString(password)
	if err != nil {
		return 0, err
	}
	folder, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}

	accountSID, _, _, err := syscall.LookupSID("", account)
	if err != nil {
		return 0, fmt.Errorf("find the account %s: %w", account, err)
	}
	accountText, err := accountSID.String()
	if err != nil {
		return 0, err
	}
	ownText, err := currentUser()
	if err != nil {
		return 0, err
	}
	// The handles stay open until the launcher ends, as the job's does.
	desktop, _, err := privateDesktop(accountText, ownText)
	if err != nil {
		return 0, err
	}
	desktopPtr, err := syscall.UTF16PtrFromString(desktop)
	if err != nil {
		return 0, err
	}

	job, _, err := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return 0, fmt.Errorf("create the job that holds the command's tree: %w", err)
	}
	const killOnClose, extendedLimits = 0x2000, 9
	limits := jobExtendedLimits{basic: jobBasicLimits{limitFlags: killOnClose}}
	if r, _, err := procSetInformationJobObject.Call(job, extendedLimits, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); r == 0 {
		return 0, fmt.Errorf("set up the job that holds the command's tree: %w", err)
	}

	si := syscall.StartupInfo{Flags: syscall.STARTF_USESTDHANDLES, Desktop: desktopPtr,
		StdInput: syscall.Handle(os.Stdin.Fd()), StdOutput: syscall.Handle(os.Stdout.Fd()), StdErr: syscall.Handle(os.Stderr.Fd())}
	si.Cb = uint32(unsafe.Sizeof(si))
	for _, h := range []syscall.Handle{si.StdInput, si.StdOutput, si.StdErr} {
		const inherit = 1
		procSetHandleInformation.Call(uintptr(h), inherit, inherit)
	}
	var pi syscall.ProcessInformation
	// The account's own profile and environment: nothing of the user's reaches the command.
	const withProfile, suspended, unicodeEnvironment, noWindow = 1, 0x4, 0x400, 0x08000000
	if r, _, err := procCreateProcessWithLogonW.Call(
		uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(local)), uintptr(unsafe.Pointer(secret)),
		withProfile, 0, uintptr(unsafe.Pointer(&line[0])), suspended|unicodeEnvironment|noWindow, 0,
		uintptr(unsafe.Pointer(folder)), uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi))); r == 0 {
		if errors.Is(err, errorLogonFailure) {
			return 0, fmt.Errorf("the account %s does not exist or the password kept for it is wrong; run `ada isolation password %s`", account, account)
		}
		return 0, fmt.Errorf("start %s as the account %s: %w", argv[0], account, err)
	}
	defer syscall.CloseHandle(pi.Thread)
	defer syscall.CloseHandle(pi.Process)
	// Still suspended: nothing has run, so nothing can have left the job.
	if r, _, err := procAssignProcessToJobObject.Call(job, uintptr(pi.Process)); r == 0 {
		syscall.TerminateProcess(pi.Process, launchFailed)
		return 0, fmt.Errorf("hold the command's tree in a job: %w", err)
	}
	if r, _, err := procResumeThread.Call(uintptr(pi.Thread)); r == 0xFFFFFFFF {
		syscall.TerminateProcess(pi.Process, launchFailed)
		return 0, fmt.Errorf("start %s: %w", argv[0], err)
	}
	if _, err := syscall.WaitForSingleObject(pi.Process, syscall.INFINITE); err != nil {
		return 0, err
	}
	var code uint32
	if err := syscall.GetExitCodeProcess(pi.Process, &code); err != nil {
		return 0, err
	}
	return int(code), nil
}
