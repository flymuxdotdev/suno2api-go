package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/flymuxdotdev/suno2api-go/configs"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	"github.com/go-kratos/kratos/v3/config"
	"github.com/go-kratos/kratos/v3/config/env"
	"github.com/go-kratos/kratos/v3/config/file"
	"google.golang.org/protobuf/reflect/protoreflect"
)

var configPlaceholderRegexp = regexp.MustCompile(`\$\{([^}]+)\}`)

// embeddedConfigSource serves the built-in configs/config.yaml bytes to Kratos
// config without touching the filesystem.
type embeddedConfigSource struct {
	data []byte
}

func (s embeddedConfigSource) Load() ([]*config.KeyValue, error) {
	return []*config.KeyValue{{
		Key:    "embedded/config.yaml",
		Value:  s.data,
		Format: "yaml",
	}}, nil
}

func (s embeddedConfigSource) Watch() (config.Watcher, error) {
	return &noopConfigWatcher{stop: make(chan struct{})}, nil
}

type noopConfigWatcher struct {
	once sync.Once
	stop chan struct{}
}

func (w *noopConfigWatcher) Next() ([]*config.KeyValue, error) {
	<-w.stop
	return nil, context.Canceled
}

func (w *noopConfigWatcher) Stop() error {
	w.once.Do(func() { close(w.stop) })
	return nil
}

// newBootstrapResolver expands ${VAR:default} placeholders and converts scalar
// values strictly according to the target protobuf field's kind. Unlike Kratos'
// WithResolveActualTypes(true), string fields (secrets, passwords, API keys)
// are never coerced into numbers/booleans and never have surrounding quotes
// stripped.
func newBootstrapResolver(rootDesc protoreflect.MessageDescriptor) config.Resolver {
	return func(input map[string]any) error {
		resolveMap(input, input, rootDesc)
		return nil
	}
}

func resolveMap(root, sub map[string]any, desc protoreflect.MessageDescriptor) {
	for k, v := range sub {
		var fd protoreflect.FieldDescriptor
		if desc != nil {
			fd = desc.Fields().ByName(protoreflect.Name(k))
			if fd == nil {
				fd = desc.Fields().ByJSONName(k)
			}
		}
		switch vt := v.(type) {
		case string:
			expanded := expandPlaceholders(vt, root)
			sub[k] = coerceForField(expanded, fd)
		case map[string]any:
			var childDesc protoreflect.MessageDescriptor
			if fd != nil && fd.Kind() == protoreflect.MessageKind {
				childDesc = fd.Message()
			}
			resolveMap(root, vt, childDesc)
		case []any:
			var elemDesc protoreflect.MessageDescriptor
			if fd != nil && fd.Kind() == protoreflect.MessageKind {
				elemDesc = fd.Message()
			}
			for i, item := range vt {
				switch it := item.(type) {
				case string:
					expanded := expandPlaceholders(it, root)
					vt[i] = coerceForField(expanded, fd)
				case map[string]any:
					resolveMap(root, it, elemDesc)
				}
			}
			sub[k] = vt
		}
	}
}

func expandPlaceholders(s string, root map[string]any) string {
	return configPlaceholderRegexp.ReplaceAllStringFunc(s, func(match string) string {
		inner := match[2 : len(match)-1]
		name, defVal, hasDef := strings.Cut(inner, ":")
		name = strings.TrimSpace(name)
		if v, ok := lookupConfigValue(root, name); ok {
			return v
		}
		if hasDef {
			return defVal
		}
		return ""
	})
}

func lookupConfigValue(root map[string]any, name string) (string, bool) {
	if raw, ok := root[name]; ok {
		return scalarToString(raw)
	}
	parts := strings.Split(name, ".")
	cur := root
	for i, p := range parts {
		raw, ok := cur[p]
		if !ok {
			return "", false
		}
		if i == len(parts)-1 {
			return scalarToString(raw)
		}
		next, ok := raw.(map[string]any)
		if !ok {
			return "", false
		}
		cur = next
	}
	return "", false
}

func scalarToString(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case []byte:
		return string(t), true
	case bool:
		return strconv.FormatBool(t), true
	case int:
		return strconv.Itoa(t), true
	case int64:
		return strconv.FormatInt(t, 10), true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	default:
		return "", false
	}
}

func coerceForField(s string, fd protoreflect.FieldDescriptor) any {
	if fd == nil {
		return s
	}
	switch fd.Kind() {
	case protoreflect.BoolKind:
		if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
			return b
		}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		if i, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
			return i
		}
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		if u, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64); err == nil {
			return u
		}
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return f
		}
	}
	return s
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// discoverConfigPath checks the fixed set of local config locations when -conf
// was omitted:
//  1. ./configs/config.yaml
//  2. ../../configs/config.yaml (for running from cmd/server)
//  3. <executable dir>/configs/config.yaml
//
// It never walks arbitrary parent directories. Returns empty string when none
// exist, signalling fallback to the embedded default template.
func discoverConfigPath(exePath string) string {
	candidates := []string{
		filepath.Join("configs", "config.yaml"),
		filepath.Join("..", "..", "configs", "config.yaml"),
	}
	if exePath != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(exePath), "configs", "config.yaml"))
	}
	for _, p := range candidates {
		if isRegularFile(p) {
			return p
		}
	}
	return ""
}

// loadConfig reads configuration from explicit path (when non-empty, must exist)
// or auto-discovered local configs / embedded default template, overlaid with
// SUNO2API_* environment variables.
func loadConfig(path string) (*conf.Bootstrap, func(), error) {
	exePath, _ := os.Executable()
	bc, _, closeFn, err := loadBootstrapConfig(path, exePath)
	return bc, closeFn, err
}

func isSupportedConfigExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".yaml", ".yml", ".json", ".toml", ".xml":
		return true
	default:
		return false
	}
}

func configFileSources(path string) ([]config.Source, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("config path %q: %w", path, err)
	}
	if !info.IsDir() {
		return []config.Source{file.NewSource(path)}, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("read config dir %q: %w", path, err)
	}
	var sources []config.Source
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if !isSupportedConfigExt(entry.Name()) {
			continue
		}
		sources = append(sources, file.NewSource(filepath.Join(path, entry.Name())))
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("config dir %q contains no config files", path)
	}
	return sources, nil
}

func loadBootstrapConfig(flagPath, exePath string) (*conf.Bootstrap, string, func(), error) {
	trimmed := strings.TrimSpace(flagPath)
	sources := []config.Source{embeddedConfigSource{data: configs.DefaultYAML}}
	sourceLabel := "embedded"

	if trimmed != "" {
		fileSources, err := configFileSources(trimmed)
		if err != nil {
			return nil, "", nil, err
		}
		sources = append(sources, fileSources...)
		sourceLabel = trimmed
	} else if discovered := discoverConfigPath(exePath); discovered != "" {
		sources = append(sources, file.NewSource(discovered))
		sourceLabel = discovered
	}
	sources = append(sources, env.NewSource("SUNO2API_"))

	c := config.New(
		config.WithSource(sources...),
		config.WithResolver(newBootstrapResolver(new(conf.Bootstrap).ProtoReflect().Descriptor())),
	)
	if err := c.Load(); err != nil {
		c.Close()
		return nil, "", nil, err
	}
	var bc conf.Bootstrap
	if err := c.Scan(&bc); err != nil {
		c.Close()
		return nil, "", nil, err
	}
	return &bc, sourceLabel, func() { c.Close() }, nil
}
