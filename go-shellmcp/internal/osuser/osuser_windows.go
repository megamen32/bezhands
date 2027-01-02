package osuser

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const Supported = true

// SignedIn is the ordinary user of a machine whose settings name none: whoever
// is signed in to Windows at that moment.
const SignedIn = "signed-in-user"

var errNobody = errors.New("nobody is signed in to Windows, so there is no ordinary user to run this as; ask for run_as_user \"root\"")

// Privileged reports whether this process has the rights of an administrator.
func Privileged() bool { return windows.GetCurrentProcessToken().IsElevated() }

func Ordinary() string {
	if Privileged() {
		return SignedIn
	}
	return ""
}

func userToken(session uint32) (windows.Token, error) {
	var token windows.Token
	err := windows.WTSQueryUserToken(session, &token)
	return token, err
}

var sessions = func() ([]uint32, error) {
	var first *windows.WTS_SESSION_INFO
	var count uint32
	if err := windows.WTSEnumerateSessions(0, 0, 1, &first, &count); err != nil {
		return nil, err
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(first)))
	// The one at the screen first, then remote ones. A locked or left session
	// still has its user.
	var active, left []uint32
	for _, session := range unsafe.Slice(first, count) {
		switch {
		case session.SessionID == 0: // services
		case session.State == windows.WTSActive:
			active = append(active, session.SessionID)
		case session.State == windows.WTSDisconnected:
			left = append(left, session.SessionID)
		}
	}
	return append(active, left...), nil
}

// Lookup finds the sign-in session of a user, or of anybody for SignedIn.
func Lookup(name string) (Account, error) {
	ids, err := sessions()
	if err != nil {
		return Account{}, fmt.Errorf("sessions of Windows: %w", err)
	}
	for _, id := range ids {
		token, err := userToken(id)
		if err != nil {
			continue
		}
		account, err := describe(token)
		token.Close()
		if err != nil {
			return Account{}, err
		}
		_, short, _ := strings.Cut(account.Name, `\`)
		if name == SignedIn || strings.EqualFold(name, account.Name) || strings.EqualFold(name, short) {
			account.Session = id
			return account, nil
		}
	}
	return Account{}, errNobody
}

func describe(token windows.Token) (Account, error) {
	who, err := token.GetTokenUser()
	if err != nil {
		return Account{}, err
	}
	name, domain, _, err := who.User.Sid.LookupAccount("")
	if err != nil {
		return Account{}, err
	}
	home, err := token.GetUserProfileDirectory()
	return Account{Name: domain + `\` + name, Home: home}, err
}

// ordinaryToken is the user as an unelevated program sees them. Windows gives
// it ready where it asks before elevation, and the full one where it does not.
func ordinaryToken(session uint32) (windows.Token, error) {
	token, err := userToken(session)
	if err != nil {
		return 0, err
	}
	if !token.IsElevated() {
		return token, nil
	}
	defer token.Close()
	return withoutAdministrator(token)
}

var createRestrictedToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")

const luaToken = 4 // the filter that Windows itself uses for a sign-in

func withoutAdministrator(token windows.Token) (limited windows.Token, err error) {
	if ok, _, failed := createRestrictedToken.Call(uintptr(token), luaToken, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&limited))); ok == 0 {
		return 0, fmt.Errorf("limited token: %w", failed)
	}
	defer func() {
		if err != nil {
			limited.Close()
		}
	}()
	who, err := token.GetTokenUser()
	if err != nil {
		return 0, err
	}
	// New objects of the full token belong to Administrators, which this token
	// no longer is.
	owner := struct{ Owner *windows.SID }{who.User.Sid}
	if err = setToken(limited, windows.TokenOwner, unsafe.Pointer(&owner), unsafe.Sizeof(owner)); err != nil {
		return 0, err
	}
	rights, err := windows.SecurityDescriptorFromString("D:(A;;GA;;;SY)(A;;GA;;;" + who.User.Sid.String() + ")")
	if err != nil {
		return 0, err
	}
	dacl, _, err := rights.DACL()
	if err != nil {
		return 0, err
	}
	access := struct{ DefaultDacl *windows.ACL }{dacl}
	if err = setToken(limited, windows.TokenDefaultDacl, unsafe.Pointer(&access), unsafe.Sizeof(access)); err != nil {
		return 0, err
	}
	medium, err := windows.CreateWellKnownSid(windows.WinMediumLabelSid)
	if err != nil {
		return 0, err
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: medium, Attributes: windows.SE_GROUP_INTEGRITY}}
	if err = setToken(limited, windows.TokenIntegrityLevel, unsafe.Pointer(&label), uintptr(label.Size())); err != nil {
		return 0, err
	}
	if limited.IsElevated() {
		if member, err := isAdministrator(limited); err != nil || member {
			return 0, errors.Join(errNotOrdinary, err)
		}
	}
	return limited, nil
}

func setToken(token windows.Token, class uint32, value unsafe.Pointer, size uintptr) error {
	return windows.SetTokenInformation(token, class, (*byte)(value), uint32(size))
}

func isAdministrator(token windows.Token) (bool, error) {
	group, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return false, err
	}
	seen, err := impersonation(token)
	if err != nil {
		return false, err
	}
	defer seen.Close()
	return seen.IsMember(group)
}

func impersonation(token windows.Token) (windows.Token, error) {
	var out windows.Token
	err := windows.DuplicateTokenEx(token, windows.TOKEN_QUERY|windows.TOKEN_IMPERSONATE, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &out)
	return out, err
}

func become(account Account) (restore func() error, err error) {
	token, err := ordinaryToken(account.Session)
	if err != nil {
		return nil, err
	}
	defer token.Close()
	thread, err := impersonation(token)
	if err != nil {
		return nil, err
	}
	defer thread.Close()
	if err := windows.SetThreadToken(nil, thread); err != nil {
		return nil, err
	}
	return windows.RevertToSelf, nil
}

// Prepare makes cmd start as account, with the environment and the home of that
// user. Nothing of the environment of this process goes along: its keys do not
// belong to the user.
func Prepare(cmd *exec.Cmd, account Account) error {
	token, err := ordinaryToken(account.Session)
	if err != nil {
		return err
	}
	runtime.AddCleanup(cmd, func(token windows.Token) { token.Close() }, token)
	if cmd.Env, err = token.Environ(false); err != nil {
		return err
	}
	if cmd.Dir == "" {
		cmd.Dir = account.Home
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(token), HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	return nil
}

// CloseFolder leaves a folder and all in it to the system and administrators.
// The programs in bin the user may still read and start, never change: some of
// them, like the adapter of the screen, run as the user. No error means that
// the user was looked at and stays out.
func CloseFolder(path, bin string) error {
	if err := setRights(path, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", windows.PROTECTED_DACL_SECURITY_INFORMATION); err != nil {
		return err
	}
	if err := setRights(bin, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)", windows.PROTECTED_DACL_SECURITY_INFORMATION); err != nil {
		return err
	}
	// What lies inside follows its folder, also where it had rights or an owner
	// of its own: an owner may always give the rights back.
	err := filepath.WalkDir(path, func(name string, entry os.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil // a log or a lock that is gone by now
		}
		if err != nil || name == path || !entry.IsDir() && !entry.Type().IsRegular() {
			return err
		}
		if strings.EqualFold(name, bin) {
			return filepath.SkipDir
		}
		if err := setRights(name, "O:BAD:", windows.UNPROTECTED_DACL_SECURITY_INFORMATION); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return staysClosed(path, bin)
}

// CanCloseFolder tells whether CloseFolder may change the rights of both.
func CanCloseFolder(path, bin string) error {
	for _, folder := range []string{bin, path} {
		name, err := windows.UTF16PtrFromString(folder)
		if err != nil {
			return err
		}
		handle, err := windows.CreateFile(name, windows.READ_CONTROL|windows.WRITE_DAC|windows.WRITE_OWNER, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return fmt.Errorf("rights of %s: %w", folder, err)
		}
		_ = windows.CloseHandle(handle)
	}
	return nil
}

// staysClosed looks with the eyes of the user.
func staysClosed(path, bin string) error {
	account, err := Lookup(SignedIn)
	if err != nil {
		return nil // nobody is signed in, so nothing runs as the user either
	}
	names, err := filepath.Glob(filepath.Join(path, "*"))
	if err != nil {
		return err
	}
	inside, err := filepath.Glob(filepath.Join(path, "*", "*"))
	if err != nil {
		return err
	}
	open := ""
	err = Do(account, func() {
		for _, name := range append(append(names, inside...), path) {
			if strings.EqualFold(name, bin) || strings.EqualFold(filepath.Dir(name), bin) {
				continue
			}
			if file, err := os.Open(name); err == nil {
				_ = file.Close()
				open = name
				return
			}
		}
	})
	if err == nil && open != "" {
		err = fmt.Errorf("%s stays open to %s", open, account.Name)
	}
	return err
}

func setRights(path, wanted string, inherit windows.SECURITY_INFORMATION) error {
	rights, err := windows.SecurityDescriptorFromString(wanted)
	if err != nil {
		return err
	}
	owner, _, err := rights.Owner()
	if err != nil {
		return err
	}
	dacl, _, err := rights.DACL()
	if err != nil {
		return err
	}
	err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|inherit, owner, nil, dacl, nil)
	if err != nil {
		return fmt.Errorf("rights of %s: %w", path, err)
	}
	return nil
}
