//go:build windows

package main

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	patCredentialNamespace = "Idemnia/SwornCard/KimiWork/"
	patCredentialUser      = "SwornCard"
	patServiceEndpoint     = "https://connect.sworncard.ru/mcp"

	credTypeGeneric         = 1
	credPersistLocalMachine = 2
	maxCredentialBlobSize   = 5 * 512

	credUIFlagsDoNotPersist        = 0x00000002
	credUIFlagsExcludeCertificates = 0x00000008
	credUIFlagsAlwaysShowUI        = 0x00000080
	credUIFlagsGenericCredentials  = 0x00040000
	credUIFlagsKeepUsername        = 0x00100000

	errorCancelled = 1223
	errorNotFound  = 1168
)

var (
	errPATNotFound       = errors.New("stored SwornCard credential not found")
	errPATPromptCanceled = errors.New("SwornCard credential entry canceled")

	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procGetSystemDirectoryW = kernel32.NewProc("GetSystemDirectoryW")
	advapi32                = syscall.NewLazyDLL("advapi32.dll")
	procCredWriteW          = advapi32.NewProc("CredWriteW")
	procCredReadW           = advapi32.NewProc("CredReadW")
	procCredFree            = advapi32.NewProc("CredFree")
)

type credentialW struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        syscall.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         unsafe.Pointer
	TargetAlias        *uint16
	UserName           *uint16
}

type credUIInfoW struct {
	Size        uint32
	Parent      uintptr
	MessageText *uint16
	CaptionText *uint16
	Banner      uintptr
}

// promptPAT shows the native Windows credential dialog. The PAT is returned
// through the dialog's masked password field and is never accepted through the
// environment, command line, console, or a file.
func promptPAT() (string, error) {
	credUIPath, err := systemDLLPath("credui.dll")
	if err != nil {
		return "", err
	}
	credUI := syscall.NewLazyDLL(credUIPath)
	procCredUIPromptForCredentialsW := credUI.NewProc("CredUIPromptForCredentialsW")
	if err := procCredUIPromptForCredentialsW.Find(); err != nil {
		return "", errors.New("Windows credential dialog is unavailable")
	}

	target, err := utf16String("SwornCard Kimi Work")
	if err != nil {
		return "", errors.New("could not prepare the SwornCard credential dialog")
	}
	message, err := utf16String("Enter your SwornCard personal access token for Kimi Work.\r\n\r\nOfficial service:\r\n" + patServiceEndpoint)
	if err != nil {
		return "", errors.New("could not prepare the SwornCard credential dialog")
	}
	caption, err := utf16String("SwornCard")
	if err != nil {
		return "", errors.New("could not prepare the SwornCard credential dialog")
	}

	username := make([]uint16, 514)
	initialUsername, err := utf16String(patCredentialUser)
	if err != nil {
		return "", errors.New("could not prepare the SwornCard credential dialog")
	}
	copy(username, initialUsername)

	// CREDUI_MAX_PASSWORD_LENGTH is 256 characters. One extra element is kept
	// for the terminating NUL written by CredUI.
	password := make([]uint16, 257)
	defer zeroUint16(password)

	ui := credUIInfoW{
		Size:        uint32(unsafe.Sizeof(credUIInfoW{})),
		MessageText: &message[0],
		CaptionText: &caption[0],
	}
	var save uint32
	flags := uintptr(credUIFlagsDoNotPersist |
		credUIFlagsExcludeCertificates |
		credUIFlagsAlwaysShowUI |
		credUIFlagsGenericCredentials |
		credUIFlagsKeepUsername)

	status, _, _ := procCredUIPromptForCredentialsW.Call(
		uintptr(unsafe.Pointer(&ui)),
		uintptr(unsafe.Pointer(&target[0])),
		0,
		0,
		uintptr(unsafe.Pointer(&username[0])),
		uintptr(len(username)),
		uintptr(unsafe.Pointer(&password[0])),
		uintptr(len(password)),
		uintptr(unsafe.Pointer(&save)),
		flags,
	)
	runtime.KeepAlive(ui)
	runtime.KeepAlive(target)
	runtime.KeepAlive(message)
	runtime.KeepAlive(caption)
	runtime.KeepAlive(username)
	runtime.KeepAlive(password)

	if uint32(status) == errorCancelled {
		return "", errPATPromptCanceled
	}
	if status != 0 {
		return "", newWin32Error("credential dialog", uint32(status))
	}

	token := syscall.UTF16ToString(password)
	if token == "" {
		return "", errors.New("SwornCard personal access token is empty")
	}
	return token, nil
}

// savePAT replaces the generic credential for one connection. Windows scopes
// generic credentials to the current user; LOCAL_MACHINE persistence means the
// credential remains available to that user after sign-out on this machine.
func savePAT(id, token string) error {
	target, err := credentialTarget(id)
	if err != nil {
		return err
	}
	if token == "" {
		return errors.New("SwornCard personal access token is empty")
	}

	blob := []byte(token)
	defer zeroBytes(blob)
	if len(blob) > maxCredentialBlobSize {
		return errors.New("SwornCard personal access token is too long")
	}

	username, err := utf16String(patCredentialUser)
	if err != nil {
		return errors.New("could not prepare the SwornCard credential")
	}
	credential := credentialW{
		Type:               credTypeGeneric,
		TargetName:         &target[0],
		CredentialBlobSize: uint32(len(blob)),
		CredentialBlob:     &blob[0],
		Persist:            credPersistLocalMachine,
		UserName:           &username[0],
	}

	result, _, callErr := procCredWriteW.Call(
		uintptr(unsafe.Pointer(&credential)),
		0,
	)
	runtime.KeepAlive(credential)
	runtime.KeepAlive(target)
	runtime.KeepAlive(username)
	runtime.KeepAlive(blob)
	if result == 0 {
		return newWin32Error("credential write", win32Code(callErr))
	}
	return nil
}

// readPAT returns the credential for exactly one connection target. Its error
// paths report only a fixed operation name and a numeric Windows status code.
func readPAT(id string) (string, error) {
	target, err := credentialTarget(id)
	if err != nil {
		return "", err
	}

	var credential *credentialW
	result, _, callErr := procCredReadW.Call(
		uintptr(unsafe.Pointer(&target[0])),
		credTypeGeneric,
		0,
		uintptr(unsafe.Pointer(&credential)),
	)
	runtime.KeepAlive(target)
	if result == 0 {
		code := win32Code(callErr)
		if code == errorNotFound {
			return "", errPATNotFound
		}
		return "", newWin32Error("credential read", code)
	}
	if credential == nil {
		return "", errors.New("credential read returned no credential")
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(credential)))

	size := int(credential.CredentialBlobSize)
	if size == 0 || credential.CredentialBlob == nil {
		return "", errors.New("stored SwornCard credential is empty")
	}
	if size < 0 || size > maxCredentialBlobSize {
		return "", errors.New("stored SwornCard credential has an invalid size")
	}

	// Copy before CredFree releases the Windows-owned CREDENTIAL buffer.
	bytes := make([]byte, size)
	copy(bytes, unsafe.Slice(credential.CredentialBlob, size))
	token := string(bytes)
	zeroBytes(bytes)
	return token, nil
}

func credentialTarget(id string) ([]uint16, error) {
	if id == "" || len(id) > 256 {
		return nil, errors.New("invalid SwornCard connection ID")
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.') {
			return nil, errors.New("invalid SwornCard connection ID")
		}
	}
	return utf16String(patCredentialNamespace + id)
}

func utf16String(value string) ([]uint16, error) {
	encoded, err := syscall.UTF16FromString(value)
	if err != nil {
		return nil, errors.New("text contains an invalid NUL character")
	}
	return encoded, nil
}

func systemDLLPath(name string) (string, error) {
	// The first call obtains the required buffer length including the NUL.
	length, _, callErr := procGetSystemDirectoryW.Call(0, 0)
	if length == 0 {
		return "", newWin32Error("system directory lookup", win32Code(callErr))
	}
	buffer := make([]uint16, int(length)+1)
	written, _, callErr := procGetSystemDirectoryW.Call(
		uintptr(unsafe.Pointer(&buffer[0])),
		uintptr(len(buffer)),
	)
	runtime.KeepAlive(buffer)
	if written == 0 || written >= uintptr(len(buffer)) {
		return "", newWin32Error("system directory lookup", win32Code(callErr))
	}
	directory := syscall.UTF16ToString(buffer[:written])
	if directory == "" {
		return "", errors.New("system directory lookup returned an empty path")
	}
	return directory + `\` + name, nil
}

func win32Code(err error) uint32 {
	if errno, ok := err.(syscall.Errno); ok {
		return uint32(errno)
	}
	return 0
}

func newWin32Error(operation string, code uint32) error {
	if code == 0 {
		return fmt.Errorf("%s failed", operation)
	}
	return fmt.Errorf("%s failed (Windows error %d)", operation, code)
}

func zeroBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}

func zeroUint16(value []uint16) {
	for i := range value {
		value[i] = 0
	}
}
