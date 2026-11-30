package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
)

const version = "0.1.0"
const endpoint = "https://connect.sworncard.ru/mcp"

var connectionID = regexp.MustCompile(`^pc_[A-Za-z0-9_-]{43}$`)
var personalToken = regexp.MustCompile(`^scpat1\.(pc_[A-Za-z0-9_-]{43})\.[A-Za-z0-9_-]{43}$`)

func connectionFromPAT(token string) (string, bool) {
	parts := personalToken.FindStringSubmatch(token)
	if len(parts) != 2 {
		return "", false
	}
	return parts[1], true
}

func matchesConnection(token, id string) bool {
	connection, ok := connectionFromPAT(token)
	return ok && connection == id
}

type registration struct {
	ConnectionID string `json:"connectionId"`
	PluginID     string `json:"pluginId"`
	PluginDir    string `json:"pluginDir"`
}

func programName() string {
	if runtime.GOOS == "windows" {
		return "sworncard-work.exe"
	}
	return "sworncard-work"
}

func pluginFiles(name, exe, id string) (map[string][]byte, error) {
	short := "Use your SwornCard passport to discover services and request authorized operations."
	labels := map[string]string{"displayName": "SwornCard", "description": short}
	iface := map[string]any{
		"displayName": "SwornCard", "shortDescription": short, "longDescription": short,
		"developerName": "Idemnia", "websiteURL": "https://idemnia.ru", "category": "PRODUCTIVITY",
		"defaultLocale": "en-US", "locales": "./locales/", "hostKind": "local", "platforms": []string{"windows", "macos"},
		"tryPrompts":   []string{"Check my connection and show the services available through SwornCard."},
		"mcpOverrides": map[string]any{name: labels},
	}
	manifest := map[string]any{"name": name, "version": version, "author": "Idemnia",
		"description": short, "interface": iface, "mcpServers": map[string]any{name: map[string]any{"command": "./" + programName(), "args": []string{"serve", id}}}}
	zh := "通过 SwornCard 护照查询可用服务并执行授权操作。"
	translation := map[string]any{"displayName": "SwornCard", "shortDescription": zh, "longDescription": zh,
		"developerName": "Idemnia", "tryPrompts": []string{"检查我的连接并显示 SwornCard 可用的服务。"},
		"mcpOverrides": map[string]any{name: map[string]string{"displayName": "SwornCard", "description": zh}}}
	binary, err := os.ReadFile(exe)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{programName(): binary}
	for path, doc := range map[string]any{"kimi.plugin.json": manifest, "locales/zh-CN.json": translation} {
		data, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return nil, err
		}
		files[path] = append(data, '\n')
	}
	return files, nil
}

// Each version and connection gets immutable plugin sources. Rotation only changes the vault item.
func preparePlugin(base, exe, id string) (registration, error) {
	sum := sha256.Sum256([]byte(id))
	name := fmt.Sprintf("sworncard-work-%x", sum[:10])
	files, err := pluginFiles(name, exe, id)
	if err != nil {
		return registration{}, err
	}
	// Locally compiled binaries can differ after an OS or SDK update. Keep both
	// sources addressable while preserving the same Personal ID and vault item.
	build := sha256.Sum256(files[programName()])
	root := filepath.Join(base, "Idemnia", "SwornCard", "KimiWork", fmt.Sprintf("v%s-%x", version, build[:12]), "personal")
	path := filepath.Join(root, name)
	info := registration{ConnectionID: id, PluginID: name, PluginDir: path}
	if err = os.MkdirAll(root, 0700); err != nil {
		return info, err
	}
	temp, err := os.MkdirTemp(root, ".prepare-")
	if err != nil {
		return info, err
	}
	defer os.RemoveAll(temp)
	if err = os.Mkdir(filepath.Join(temp, "locales"), 0700); err != nil {
		return info, err
	}
	for rel, data := range files {
		mode := os.FileMode(0600)
		if rel == programName() {
			mode = 0700
		}
		if err = os.WriteFile(filepath.Join(temp, rel), data, mode); err != nil {
			return info, err
		}
	}
	if err = os.Rename(temp, path); err == nil {
		return info, nil
	}
	// Another setup or an earlier attempt can have published the same manifest.
	rootEntries, err := os.ReadDir(path)
	if err != nil || len(rootEntries) != 3 {
		return info, errors.New("existing Work plugin differs from this release")
	}
	locales, err := os.ReadDir(filepath.Join(path, "locales"))
	if err != nil || len(locales) != 1 {
		return info, errors.New("existing Work locales differ from this release")
	}
	for rel, want := range files {
		file := filepath.Join(path, rel)
		stat, e := os.Lstat(file)
		if e != nil || !stat.Mode().IsRegular() || stat.Size() != int64(len(want)) {
			return info, errors.New("existing Work plugin differs from this release")
		}
		got, e := os.ReadFile(file)
		if e != nil || !bytes.Equal(got, want) {
			return info, errors.New("existing Work plugin differs from this release")
		}
	}
	return info, nil
}

func selectedConnection(token, explicit string) (string, error) {
	id, ok := connectionFromPAT(token)
	if !ok {
		return "", errors.New("invalid SwornCard personal access token")
	}
	if explicit != "" && explicit != id {
		return "", errors.New("PAT does not match the connection selected in the cabinet")
	}
	return id, nil
}

func setup(explicit string, out io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return errors.New("cannot locate the Work client")
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return errors.New("cannot locate the personal configuration directory")
	}
	token, err := promptPAT()
	if err != nil {
		return err
	}
	id, err := selectedConnection(token, explicit)
	if err != nil {
		return err
	}
	reg, err := preparePlugin(base, exe, id)
	if err != nil {
		return errors.New("cannot prepare the personal plugin; check the installed Work release and permissions")
	}
	if err = savePAT(id, token); err != nil {
		return errors.New("could not save the PAT in the system credential store")
	}
	return json.NewEncoder(out).Encode(reg)
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: sworncard-work setup [connectionId] | serve <connectionId>")
	}
	switch args[0] {
	case "setup":
		if len(args) > 2 || (len(args) == 2 && !connectionID.MatchString(args[1])) {
			return errors.New("usage: sworncard-work setup [connectionId]")
		}
		explicit := ""
		if len(args) == 2 {
			explicit = args[1]
		}
		return setup(explicit, os.Stdout)
	case "serve":
		if len(args) != 2 || !connectionID.MatchString(args[1]) {
			return errors.New("usage: sworncard-work serve <connectionId>")
		}
		return serve(os.Stdin, os.Stdout, newClient(args[1], readPAT))
	default:
		return errors.New("unsupported Work client command")
	}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
