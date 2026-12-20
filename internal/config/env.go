package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type SettingMode string

const (
	ModeLive    SettingMode = "live"
	ModeRestart SettingMode = "restart"
)

type EnvSetting struct {
	Key       string
	Value     string
	Sensitive bool
	Mode      SettingMode
}

func (p Profile) EnvSettings() []EnvSetting {
	authMode := "required"
	identityTiers := "account"
	discoverable := "true"
	if p.Security == SecurityStrict {
		discoverable = "false"
	}
	if p.Security == SecurityCommunity {
		identityTiers = "account,local"
	}

	settings := []EnvSetting{
		{Key: "SERVER_NAME", Value: p.Name, Mode: ModeLive},
		// The generated deployment is a container. It must listen on the
		// container interface; Profile.Host controls the host-side port binding.
		{Key: "HOST", Value: "0.0.0.0", Mode: ModeRestart},
		{Key: "PORT", Value: strconv.Itoa(p.Port), Mode: ModeRestart},
		{Key: "DATA_DIR", Value: p.DataDir, Mode: ModeRestart},
		{Key: "GRYT_AUTH_MODE", Value: authMode, Mode: ModeRestart},
		{Key: "GRYT_IDENTITY_TIERS", Value: identityTiers, Mode: ModeRestart},
		{Key: "SERVER_DISCOVERABLE", Value: discoverable, Mode: ModeLive},
		{Key: "GRYT_TRUSTED_PROXY_HOPS", Value: strconv.Itoa(p.TrustedProxyHops), Mode: ModeRestart},
		{Key: "VOICE_MAX_USERS", Value: strconv.Itoa(p.VoiceMaxUsers), Mode: ModeRestart},
		{Key: "STORAGE_BACKEND", Value: storageBackend(p.StorageBackend), Mode: ModeRestart},
		// The server refuses to start without this, deliberately: it treats the placeholder
		// as fatal rather than signing tokens with a value everybody knows.
		{Key: "JWT_SECRET", Value: p.JWTSecret, Sensitive: true, Mode: ModeRestart},
	}
	// The server reaches the SFU over the shared network by container name. Not the address
	// clients dial: that is SFU_PUBLIC_HOST below.
	settings = append(settings, EnvSetting{Key: "SFU_WS_HOST", Value: InternalSFUHost(), Mode: ModeRestart})

	// What a client is told to connect to. Falls back to localhost, which is right for
	// trying a server on the machine that hosts it and wrong for anything else.
	public := p.SFUWebSocketURL
	if public == "" {
		public = "ws://localhost:" + strconv.Itoa(SFUPort)
	}
	settings = append(settings, EnvSetting{Key: "SFU_PUBLIC_HOST", Value: public, Mode: ModeRestart})

	// The server hands these to clients for ICE. Without them it logs
	// "Missing STUN servers!" and media fails for anybody behind NAT.
	stun := DefaultSTUN
	if override, ok := p.ExtraEnv["STUN_SERVERS"]; ok {
		stun = override
	}
	settings = append(settings, EnvSetting{Key: "STUN_SERVERS", Value: stun, Mode: ModeRestart})

	// Pointed at the object store beside it, with credentials generated once
	// for this machine rather than the published minioadmin defaults.
	if p.StorageBackend == SharedStorage && p.SharedS3 != nil {
		settings = append(settings,
			EnvSetting{Key: "S3_ENDPOINT", Value: InternalS3Endpoint(), Mode: ModeRestart},
			EnvSetting{Key: "S3_REGION", Value: "auto", Mode: ModeRestart},
			EnvSetting{Key: "S3_ACCESS_KEY_ID", Value: p.SharedS3.MinIOUser, Sensitive: true, Mode: ModeRestart},
			EnvSetting{Key: "S3_SECRET_ACCESS_KEY", Value: p.SharedS3.MinIOPassword, Sensitive: true, Mode: ModeRestart},
			EnvSetting{Key: "S3_BUCKET", Value: p.SharedS3.Bucket, Mode: ModeRestart},
			EnvSetting{Key: "S3_FORCE_PATH_STYLE", Value: "true", Mode: ModeRestart},
		)
	}
	// The folder under DATA_DIR that uploads go in. Without it every upload was a 500.
	if _, set := p.ExtraEnv["S3_BUCKET"]; p.StorageBackend == "filesystem" && !set {
		settings = append(settings, EnvSetting{Key: "S3_BUCKET", Value: FilesystemBucket, Mode: ModeRestart})
	}
	// The image worker runs beside this server rather than in the shared project:
	// it reads the job queue out of this server's SQLite database.
	settings = append(settings, EnvSetting{Key: "IMAGE_WORKER_URL", Value: "http://gryt-" + p.ID + "-image-worker:8080", Mode: ModeRestart})
	keys := make([]string, 0, len(p.ExtraEnv))
	for key := range p.ExtraEnv {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		settings = append(settings, EnvSetting{
			Key:       key,
			Value:     p.ExtraEnv[key],
			Sensitive: isSensitiveKey(key),
			Mode:      ModeRestart,
		})
	}
	return settings
}

// storageBackend maps the wizard's answer onto what the server understands. "shared" is a
// deployment arrangement rather than a backend: to the server it is S3.
func storageBackend(choice string) string {
	if choice == SharedStorage {
		return "s3"
	}
	return choice
}

// SharedStorage is the wizard's name for using this machine's own object store.
const SharedStorage = "shared"

// FilesystemBucket names the uploads folder inside a filesystem server's data directory.
const FilesystemBucket = "gryt"

func isSensitiveKey(key string) bool {
	upper := strings.ToUpper(key)
	if strings.Contains(upper, "SECRET") || strings.Contains(upper, "PASSWORD") || strings.Contains(upper, "ACCESS_KEY") {
		return true
	}
	for _, part := range strings.Split(upper, "_") {
		if part == "TOKEN" || part == "KEY" {
			return true
		}
	}
	return false
}

func quoteEnv(value string) string {
	if value == "" {
		return `""`
	}
	if strings.IndexFunc(value, func(r rune) bool {
		return r == ' ' || r == '#' || r == '"' || r == '\'' || r == '\\' || r == '\n' || r == '\r'
	}) == -1 {
		return value
	}
	replacer := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n", "\r", "\\r")
	return `"` + replacer.Replace(value) + `"`
}

// Settings resolves what this server's environment actually is. A server on the shared
// object store keeps its credentials in the shared secrets file, so they attach here.
func (s *Store) Settings(profile Profile) ([]EnvSetting, error) {
	if profile.StorageBackend == SharedStorage {
		secrets, err := s.Secrets()
		if err != nil {
			return nil, err
		}
		profile.SharedS3 = &secrets
	}
	return profile.EnvSettings(), nil
}

func (s *Store) WriteEnv(profile Profile) (string, error) {
	if err := profile.Validate(); err != nil {
		return "", err
	}
	settings, err := s.Settings(profile)
	if err != nil {
		return "", err
	}
	dir := s.ServerDir(profile.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, ".env")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	w := bufio.NewWriter(file)
	_, _ = fmt.Fprintln(w, "# Managed by gryt. Edit through the TUI to preserve validation.")
	for _, setting := range settings {
		_, _ = fmt.Fprintf(w, "%s=%s\n", setting.Key, quoteEnv(setting.Value))
	}
	if err := w.Flush(); err != nil {
		_ = file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	return path, nil
}

func (s *Store) WriteCompose(profile Profile) (string, error) {
	dir := s.ServerDir(profile.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "compose.yaml")

	// The image worker reads the job queue out of this server's SQLite database, so it
	// mounts this server's data directory and there is one per server.
	settings, err := s.Settings(profile)
	if err != nil {
		return "", err
	}
	worker := fmt.Sprintf(`
  image-worker:
    image: ghcr.io/gryt-chat/image-worker:`+s.Preferences().ImageTag()+`
    container_name: gryt-%s-image-worker
    environment:
%s    volumes:
      - ./data:/data
    depends_on:
      server:
        condition: service_healthy
    networks:
      - %s
    restart: unless-stopped
    # It decodes files strangers upload. Same limits as Gryt Cloud's workers.
    mem_limit: 768m
    pids_limit: 128
`, profile.ID, workerEnvironment(settings), SharedNetwork)

	// On Linux the daemon creates ./data as root and the server runs as uid 1001, so it
	// could not open its database. Same fix as prod.yml's server-data-init.
	dataInit := fmt.Sprintf(`
  data-init:
    image: ghcr.io/gryt-chat/server:%s
    container_name: gryt-%s-data-init
    user: "0:0"
    entrypoint: ["sh", "-c", %s]
    volumes:
      - ./data:/data
    network_mode: none
    restart: "no"
`, s.Preferences().ImageTag(), profile.ID, strconv.Quote(dataInitScript))

	if err := s.writeAdminEnv(profile); err != nil {
		return "", err
	}

	content := fmt.Sprintf(`services:
  server:
    image: ghcr.io/gryt-chat/server:%s
    container_name: gryt-%s
    env_file:
      - .env
      # The management token, in a file of its own so .env stays safe to paste
      # into a report. A file rather than the CLI's environment, so the nightly
      # update timer recreates the server with it too.
      - `+AdminEnvFile+`
    ports:
      - "%s:%d:%d"
      # Management, on loopback only. The port above is bound to whatever the
      # operator chose and is meant to be reachable; this one never is. Docker
      # enforces that at the host, before anything reaches the container.
      - "127.0.0.1:%d:%d"
    environment:
      GRYT_ADMIN_PORT: "%d"
    volumes:
      - ./data:/data
    depends_on:
      data-init:
        condition: service_completed_successfully
    networks:
      - `+SharedNetwork+`
    restart: unless-stopped
    healthcheck:
      test: ["CMD", "node", "-e", "fetch('http://127.0.0.1:%d/health').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"]
      interval: 30s
      timeout: 10s
      retries: 3

%s%s
# Created by the shared project, which holds the SFU.
networks:
  `+SharedNetwork+`:
    external: true
`, s.Preferences().ImageTag(), profile.ID, profile.Host, profile.Port, profile.Port, profile.AdminPort, profile.AdminPort, profile.AdminPort, profile.Port, dataInit, worker)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// dataInitScript never fails the start: Docker Desktop's bind mounts may refuse a chown,
// and the folder is writable there anyway. On Linux a failure still shows in the log.
const dataInitScript = "chown -R 1001:1001 /data || echo 'gryt: could not hand /data to uid 1001' >&2"

// AdminEnvFile holds the management token beside .env, readable only by this user.
const AdminEnvFile = "admin.env"

// writeAdminEnv writes the token file compose.yaml names. Empty when the profile has no
// token, in which case the server starts no management listener.
func (s *Store) writeAdminEnv(profile Profile) error {
	content := "# Managed by gryt. The management API token, kept out of .env on purpose.\n"
	if profile.AdminToken != "" {
		content += "GRYT_ADMIN_TOKEN=" + quoteEnv(profile.AdminToken) + "\n"
	}
	path := filepath.Join(s.ServerDir(profile.ID), AdminEnvFile)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return err
	}
	// WriteFile keeps the mode of a file that already exists.
	return os.Chmod(path, 0o600)
}

// workerEnvironment is the server's storage settings, so the worker reads and writes
// wherever the server does whichever backend that is.
func workerEnvironment(settings []EnvSetting) string {
	var b strings.Builder
	for _, setting := range settings {
		if setting.Key != "DATA_DIR" && setting.Key != "STORAGE_BACKEND" && !strings.HasPrefix(setting.Key, "S3_") {
			continue
		}
		// Doubled so compose does not read a $ in a secret as a variable.
		value := strings.ReplaceAll(setting.Value, "$", "$$")
		fmt.Fprintf(&b, "      %s: %s\n", setting.Key, strconv.Quote(value))
	}
	return b.String()
}
