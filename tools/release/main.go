// Release artifact validation runs on the build host, including for cross builds.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/macho"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
)

func validURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(raw, " \t\r\n\"'\\") {
		return errors.New("control-plane URL must be HTTPS with a host and without credentials, query, fragment or whitespace")
	}
	return nil
}

func printDERPPins(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var pins struct {
		Plane string `json:"NIMOTE_CONNECT_DERP_CONTROL_PLANE"`
		URL   string `json:"NIMOTE_CONNECT_DERP_RELEASE_URL"`
		Key   string `json:"NIMOTE_CONNECT_DERP_RELEASE_KEY"`
	}
	if err := json.Unmarshal(data, &pins); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for _, raw := range []string{pins.Plane, pins.URL} {
		if err := validURL(raw); err != nil {
			return fmt.Errorf("%s: invalid DERP release or control-plane URL", path)
		}
	}
	key, err := base64.StdEncoding.Strict().DecodeString(pins.Key)
	var zeroKey [ed25519.PublicKeySize]byte
	if err != nil || len(key) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(key) != pins.Key || bytes.Equal(key, zeroKey[:]) {
		return fmt.Errorf("%s: fill NIMOTE_CONNECT_DERP_RELEASE_KEY with the base64 Ed25519 public key", path)
	}
	fmt.Printf("%s\t%s\t%s\n", pins.Plane, pins.URL, pins.Key)
	return nil
}

func escaped(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c >= 'A' && c <= 'Z' {
			b.WriteByte('!')
			c += 'a' - 'A'
		}
		b.WriteRune(c)
	}
	return b.String()
}

func copyLicenses(source, destination string) error {
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	found := false
	for _, e := range entries {
		n := strings.ToLower(e.Name())
		if !strings.HasPrefix(n, "license") && !strings.HasPrefix(n, "copying") && !strings.HasPrefix(n, "notice") && !strings.HasPrefix(n, "patent") && !strings.HasPrefix(n, "copyright") && !strings.HasPrefix(n, "authors") {
			continue
		}
		if e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(source, e.Name()))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(destination, 0755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(destination, e.Name()), data, 0644); err != nil {
			return err
		}
		if strings.HasPrefix(n, "license") || strings.HasPrefix(n, "copying") {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("no root license found in %s; review before packaging", source)
	}
	return nil
}

func inspect(binary, targetOS, arch, version, bundle, cache string) error {
	if !regexp.MustCompile(`^[0-9][A-Za-z0-9._-]*$`).MatchString(version) {
		return errors.New("invalid version")
	}
	record, info, err := verifyBuild(binary, targetOS, arch, version, "github.com/mobiledevloperlab/nimote-connect/cmd/nimote-connect")
	if err != nil {
		return err
	}
	if err := validURL(record.ControlPlaneURL); err != nil {
		return err
	}
	if bundle == "" {
		return nil
	}
	if err := installLicenses(info, bundle, cache); err != nil {
		return err
	}
	manifest := struct {
		Build     buildRecord
		BuildInfo any
	}{record, info}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(bundle, "BUILD.json"), append(data, '\n'), 0644)
}

func inspectHost(binary, targetOS, arch, version, moduleVersion, bundle, cache string) error {
	_, info, err := verifyBuild(binary, targetOS, arch, version, "github.com/mobiledevloperlab/nimote-connect/cmd/nimotehost")
	if err != nil {
		return err
	}
	for _, dep := range info.Deps {
		if dep.Path == "github.com/mobiledevloperlab/nimotehost" && dep.Replace == nil && dep.Version != "" && dep.Version == moduleVersion {
			if bundle == "" {
				return nil
			}
			return installLicenses(info, bundle, cache)
		}
	}
	return errors.New("commercial Host must link the pinned, unreplaced Host core")
}

func verifyBuild(binary, targetOS, arch, version, entry string) (buildRecord, *debug.BuildInfo, error) {
	data, err := os.ReadFile(binary)
	if err != nil {
		return buildRecord{}, nil, err
	}
	metadata, err := os.ReadFile(binary + ".build.json")
	if err != nil {
		return buildRecord{}, nil, fmt.Errorf("missing build manifest; rebuild with scripts/build.sh: %w", err)
	}
	var record buildRecord
	if err = json.Unmarshal(metadata, &record); err != nil {
		return buildRecord{}, nil, err
	}
	if record.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		return buildRecord{}, nil, errors.New("binary does not match build manifest SHA256")
	}
	if record.Version != version {
		return buildRecord{}, nil, errors.New("binary build manifest version does not match package version")
	}
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		return buildRecord{}, nil, fmt.Errorf("not a Go binary: %w", err)
	}
	if record.ObfuscatedBuildInfo != nil {
		if info.Path != "" || len(info.Settings) != 0 {
			return buildRecord{}, nil, errors.New("Garble build unexpectedly contains embedded Go build metadata")
		}
		if err := verifyMachO(binary, targetOS, arch); err != nil {
			return buildRecord{}, nil, err
		}
		info = record.ObfuscatedBuildInfo
	}
	if info.Path != entry {
		return buildRecord{}, nil, fmt.Errorf("unexpected Go entry point: %q, expected %q", info.Path, entry)
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	if settings["GOOS"] != targetOS || settings["GOARCH"] != arch {
		return buildRecord{}, nil, errors.New("binary OS/architecture does not match package target")
	}
	return record, info, nil
}

func verifyMachO(path, targetOS, arch string) error {
	file, err := macho.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	if targetOS != "darwin" || file.Type != macho.TypeExec ||
		!((arch == "amd64" && file.Cpu == macho.CpuAmd64) || (arch == "arm64" && file.Cpu == macho.CpuArm64)) {
		return fmt.Errorf("unexpected Mach-O executable for %s/%s: %v/%v", targetOS, arch, file.Type, file.Cpu)
	}
	return nil
}

func installLicenses(info *debug.BuildInfo, bundle, cache string) error {
	for _, dep := range info.Deps {
		if dep.Replace != nil {
			return errors.New("replaced dependencies require a separately reviewed packaging process")
		}
		dir := filepath.Join(cache, escaped(dep.Path)+"@"+escaped(dep.Version))
		if err := copyLicenses(dir, filepath.Join(bundle, "licenses", dep.Path+"@"+dep.Version)); err != nil {
			return err
		}
	}
	goRoot := runtime.GOROOT()
	if _, err := os.Stat(filepath.Join(goRoot, "LICENSE")); errors.Is(err, os.ErrNotExist) {
		goRoot = filepath.Dir(goRoot)
	}
	if err := copyLicenses(goRoot, filepath.Join(bundle, "licenses", "go")); err != nil {
		return err
	}
	return nil
}

type buildRecord struct {
	Version             string
	ControlPlaneURL     string
	SHA256              string
	ObfuscatedBuildInfo *debug.BuildInfo `json:",omitempty"`
}

func writeMetadata(binary, endpoint, version, reference string) error {
	if endpoint != "" {
		if err := validURL(endpoint); err != nil {
			return err
		}
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		return err
	}
	record := buildRecord{Version: version, ControlPlaneURL: endpoint, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	if reference != "" {
		record.ObfuscatedBuildInfo, err = buildinfo.ReadFile(reference)
		if err != nil {
			return fmt.Errorf("read reference build metadata: %w", err)
		}
	}
	data, err = json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(binary+".build.json", append(data, '\n'), 0644)
}

func main() {
	endpoint := flag.String("url", "", "validate HTTPS URL only")
	derpConfig := flag.String("derp-config", "", "validate and print the three DERP build pins")
	binary := flag.String("binary", "", "binary to inspect")
	targetOS := flag.String("os", "", "target OS")
	arch := flag.String("arch", "", "target architecture")
	version := flag.String("version", "", "expected version")
	bundle := flag.String("bundle", "", "bundle directory")
	cache := flag.String("cache", "", "Go module cache")
	moduleVersion := flag.String("module-version", "", "required Host module version")
	linkedHost := flag.Bool("host", false, "inspect the commercial Host binary")
	write := flag.Bool("write-metadata", false, "write build manifest after trusted build")
	reference := flag.String("reference", "", "matching unobfuscated build for a Garble manifest")
	flag.Parse()
	var err error
	if *derpConfig != "" {
		err = printDERPPins(*derpConfig)
	} else if *write {
		err = writeMetadata(*binary, *endpoint, *version, *reference)
	} else if *binary == "" {
		err = validURL(*endpoint)
	} else if *linkedHost {
		err = inspectHost(*binary, *targetOS, *arch, *version, *moduleVersion, *bundle, *cache)
	} else {
		err = inspect(*binary, *targetOS, *arch, *version, *bundle, *cache)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
