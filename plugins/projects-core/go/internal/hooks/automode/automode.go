package automode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"
)

func Run() int {
	_, _ = io.Copy(io.Discard, os.Stdin)
	if err := update(); err != nil {
		fmt.Fprintln(os.Stderr, "auto_mode.py:", errorText(err))
	}
	return 0
}

func errorText(err error) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return err.Error()
	}
	kind := "OSError"
	switch errno {
	case syscall.ENOENT:
		kind = "FileNotFoundError"
	case syscall.EACCES, syscall.EPERM:
		kind = "PermissionError"
	case syscall.EEXIST:
		kind = "FileExistsError"
	case syscall.EISDIR:
		kind = "IsADirectoryError"
	case syscall.ENOTDIR:
		kind = "NotADirectoryError"
	}
	message := errno.Error()
	message = strings.ToUpper(message[:1]) + message[1:]
	return fmt.Sprintf("%s(%d, '%s')", kind, errno, message)
}

func update() error {
	allowPath := filepath.Join(os.Getenv("CLAUDE_PLUGIN_ROOT"), "hooks", "auto_mode_allow.json")
	data, err := os.ReadFile(allowPath)
	if err != nil {
		return err
	}
	config, err := readJSON(data)
	if err != nil {
		return err
	}
	rules, ok := config.(*object)
	if !ok {
		return errors.New("TypeError('allow configuration is not a JSON object')")
	}
	allow, exists := rules.values["allow"]
	if !exists {
		return errors.New("KeyError('allow')")
	}

	home, ok := os.LookupEnv("HOME")
	if !ok {
		home = "~"
		if account, err := user.Current(); err == nil {
			home = account.HomeDir
		}
	} else if home == "" {
		home = "/"
	}
	path := filepath.Join(home, ".claude", "settings.json")
	settings := newObject()
	data, err = os.ReadFile(path)
	if err == nil {
		value, err := readJSON(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
		if err != nil {
			return err
		}
		settings, ok = value.(*object)
		if !ok {
			return errors.New("ValueError('settings.json is not a JSON object')")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	autoMode := newObject()
	if existing, exists := settings.values["autoMode"]; exists {
		autoMode, ok = existing.(*object)
		if !ok {
			return errors.New("ValueError('autoMode is not a JSON object')")
		}
	}
	if reflect.DeepEqual(autoMode.values["allow"], allow) {
		return nil
	}
	autoMode.set("allow", allow)
	settings.set("autoMode", autoMode)

	var output, formatted bytes.Buffer
	if err := appendJSON(&output, settings); err != nil {
		return err
	}
	if err := json.Indent(&formatted, output.Bytes(), "", "  "); err != nil {
		return err
	}
	formatted.WriteByte('\n')
	return replace(path, []byte(lineSeparators.Replace(formatted.String())))
}

func replace(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0777); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(dir, "")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if info != nil {
		mode := info.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
		if err := os.Chmod(tmp.Name(), mode); err != nil {
			return err
		}
	}
	return os.Rename(tmp.Name(), path)
}

type object struct {
	keys   []string
	values map[string]any
}

func newObject() *object {
	return &object{values: make(map[string]any)}
}

func (o *object) set(key string, value any) {
	if _, exists := o.values[key]; !exists {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

func (o *object) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, key := range o.keys {
		if i > 0 {
			out.WriteByte(',')
		}
		if err := appendJSON(&out, key); err != nil {
			return nil, err
		}
		out.WriteByte(':')
		if err := appendJSON(&out, o.values[key]); err != nil {
			return nil, err
		}
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

var lineSeparators = strings.NewReplacer(`\\`, `\\`, `\u2028`, "\u2028", `\u2029`, "\u2029")

func appendJSON(out *bytes.Buffer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return err
	}
	out.Truncate(out.Len() - 1)
	return nil
}

func readJSON(data []byte) (any, error) {
	for pos := 0; pos < len(data); {
		r, size := utf8.DecodeRune(data[pos:])
		if r == utf8.RuneError && size == 1 {
			reason := "invalid start byte"
			if !utf8.FullRune(data[pos:]) {
				reason = "unexpected end of data"
			} else if data[pos] >= 0xc2 && data[pos] <= 0xf4 {
				reason = "invalid continuation byte"
			}
			return nil, fmt.Errorf("UnicodeDecodeError('utf-8', %s, %d, %d, '%s')", bytesRepr(data), pos, pos+1, reason)
		}
		pos += size
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := readValue(decoder)
	if err == nil {
		if _, extra := decoder.Token(); extra == io.EOF {
			return value, nil
		}
		err = errors.New("Extra data")
	}
	return nil, jsonError(data, decoder.InputOffset(), err)
}

func readValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token := token.(type) {
	case json.Delim:
		if token == '{' {
			value := newObject()
			for decoder.More() {
				key, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				field, err := readValue(decoder)
				if err != nil {
					return nil, err
				}
				value.set(key.(string), field)
			}
			_, err := decoder.Token()
			if err == io.EOF {
				err = errors.New("Expecting property name enclosed in double quotes")
			}
			return value, err
		}
		items := []any{}
		for decoder.More() {
			item, err := readValue(decoder)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		_, err := decoder.Token()
		return items, err
	case json.Number:
		return normalizeNumber(token), nil
	default:
		return token, nil
	}
}

func normalizeNumber(number json.Number) json.Number {
	text := string(number)
	if !strings.ContainsAny(text, ".eE") {
		if text == "-0" {
			return "0"
		}
		return number
	}

	value, err := number.Float64()
	if err != nil {
		return number
	}
	scientific := strconv.FormatFloat(value, 'e', -1, 64)
	_, exponent, _ := strings.Cut(scientific, "e")
	power, _ := strconv.Atoi(exponent)
	if power < -4 || power >= 16 {
		return json.Number(scientific)
	}
	decimal := strconv.FormatFloat(value, 'f', -1, 64)
	if !strings.ContainsRune(decimal, '.') {
		decimal += ".0"
	}
	return json.Number(decimal)
}

func jsonError(data []byte, offset int64, err error) error {
	prefix := data[:offset]
	message := err.Error()
	if err == io.EOF {
		message = "Expecting value"
	}
	line := bytes.Count(prefix, []byte{'\n'}) + 1
	column := utf8.RuneCount(prefix[bytes.LastIndexByte(prefix, '\n')+1:]) + 1
	return fmt.Errorf("JSONDecodeError('%s: line %d column %d (char %d)')", message, line, column, utf8.RuneCount(prefix))
}

func bytesRepr(data []byte) string {
	quote := byte('\'')
	if bytes.ContainsRune(data, '\'') && !bytes.ContainsRune(data, '"') {
		quote = '"'
	}
	var out strings.Builder
	out.WriteByte('b')
	out.WriteByte(quote)
	for _, b := range data {
		switch {
		case b == quote || b == '\\':
			out.WriteByte('\\')
			out.WriteByte(b)
		case b == '\t':
			out.WriteString(`\t`)
		case b == '\r':
			out.WriteString(`\r`)
		case b == '\n':
			out.WriteString(`\n`)
		case b < 32 || b >= 127:
			fmt.Fprintf(&out, `\x%02x`, b)
		default:
			out.WriteByte(b)
		}
	}
	out.WriteByte(quote)
	return out.String()
}
