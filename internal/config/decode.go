package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
)

// configFile is what a config file may hold. Its lists are read apart from
// the rest of Config, each as a whole. port shadows Config.Port so that parse
// can tell a file that names no port from one that names port 0.
type configFile struct {
	Config
	Port     optionalPort `json:"port"`
	Accounts accountList  `json:"accounts"`
	Projects projectList  `json:"projects"`
}

// optionalPort is a port that remembers whether the file set it, so that a
// file naming no port can leave it to the platform while a file naming port 0
// is still refused. Like the decoder's handling of a scalar, null is a no-op
// that keeps the last value, so of a key written more than once the last one
// that is not null counts. again says that there was another before it.
type optionalPort struct {
	value int
	set   bool
	again bool
}

func (p *optionalPort) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil
	}
	if err := json.Unmarshal(data, &p.value); err != nil {
		// Name the key, as the decoder does for a field it reads itself, so a
		// wrong type reads "port: ..." like every other key's error.
		var wrong *json.UnmarshalTypeError
		if errors.As(err, &wrong) {
			wrong.Field = "port"
		}
		return err
	}
	p.again = p.set
	p.set = true
	return nil
}

// accountMapFile is the part of a config file that LoadAccountMap reads.
type accountMapFile struct {
	Accounts   accountList   `json:"accounts"`
	Projects   projectList   `json:"projects"`
	ClaudePath lenientString `json:"claudePath"`
}

// accountEntry is what an entry of accounts may hold.
type accountEntry struct {
	AccountSetting
	Credits creditList `json:"credits"`
}

// The lists of a config file. A list decodes into a new one, and refuses the
// keys its entries do not define. Of a key that comes twice the decoder would
// write the second list over the first, entry by entry, and leave what the
// second does not set. Here the last list replaces the first; both have to be
// lists that Load can read.
type (
	accountList []AccountSetting
	projectList []ProjectSetting
	creditList  []CreditGrant
)

func (l *accountList) UnmarshalJSON(data []byte) error {
	entries, err := decodeList[accountEntry]("accounts", data)
	if err != nil {
		return err
	}
	*l = nil
	if entries != nil {
		*l = make(accountList, len(entries))
	}
	for i, entry := range entries {
		(*l)[i] = entry.AccountSetting
		(*l)[i].Credits = entry.Credits
	}
	return nil
}

func (l *projectList) UnmarshalJSON(data []byte) (err error) {
	*l, err = decodeList[ProjectSetting]("projects", data)
	return err
}

func (l *creditList) UnmarshalJSON(data []byte) (err error) {
	*l, err = decodeList[CreditGrant]("credits", data)
	return err
}

// decodeList decodes the list that is the value of key. null is no list, as
// for the decoder.
func decodeList[T any](key string, data []byte) ([]T, error) {
	var entries []json.RawMessage
	if err := decodeStrict(data, &entries); err != nil {
		return nil, inKey(key, err)
	}
	if entries == nil {
		return nil, nil
	}
	list := make([]T, len(entries))
	for i, entry := range entries {
		if err := decodeStrict(entry, &list[i]); err != nil {
			return nil, inKey(fmt.Sprintf("%s[%d]", key, i), err)
		}
	}
	return list, nil
}

// lenientString is a string that takes any value. One that is no string leaves
// it empty, and null leaves it as it is, as the decoder leaves a string.
type lenientString string

func (s *lenientString) UnmarshalJSON(data []byte) error {
	text := string(*s)
	if json.Unmarshal(data, &text) != nil {
		text = ""
	}
	*s = lenientString(text)
	return nil
}

// utf8BOM is the byte-order mark some Windows editors start a file with.
var utf8BOM = []byte("\xef\xbb\xbf")

func trimBOM(data []byte) []byte { return bytes.TrimPrefix(data, utf8BOM) }

// decodeStrict decodes exactly one JSON value into value, rejecting keys that
// its type does not define.
func decodeStrict[T any](data []byte, value *T) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decodeOne(decoder, value)
}

// decodeOne decodes into value the one JSON value that decoder reads. Its error
// about a value of the wrong type names the key.
func decodeOne[T any](decoder *json.Decoder, value *T) error {
	if err := decoder.Decode(value); err != nil {
		var wrong *json.UnmarshalTypeError
		switch {
		case errors.Is(err, io.EOF):
			return errors.New("file is empty")
		case errors.As(err, &wrong) && wrong.Field == "":
			return typeError(wrong)
		case errors.As(err, &wrong):
			return inKey(wrong.Field, typeError(wrong))
		}
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected content after the JSON object")
	}
	return nil
}

// keyError is an error about the value of a key.
type keyError struct {
	key string // such as accounts[1].label, from the value being decoded
	err error
}

func (e *keyError) Error() string { return e.key + ": " + e.err.Error() }

func (e *keyError) Unwrap() error { return e.err }

// inKey returns err, which came up in the value of key, with key in the name
// of the one it is about.
func inKey(key string, err error) error {
	var within *keyError
	if errors.As(err, &within) {
		return &keyError{key: key + "." + within.key, err: within.err}
	}
	return &keyError{key: key, err: err}
}

// typeNames are the names of the types in Config, in the words of JSON.
var typeNames = map[reflect.Kind]string{
	reflect.String:  "a string",
	reflect.Bool:    "true or false",
	reflect.Int:     "a whole number",
	reflect.Float64: "a number",
	reflect.Slice:   "an array",
	reflect.Struct:  "an object",
}

// typeError says in the words of JSON what the decoder's error says in those of
// Go: which type a value has, and which it must have.
func typeError(wrong *json.UnmarshalTypeError) error {
	want := typeNames[wrong.Type.Kind()]
	kind, number, _ := strings.Cut(wrong.Value, " ")
	if number != "" {
		return fmt.Errorf("%s is not %s, or is too large", number, want)
	}
	switch kind {
	case "bool":
		kind = "true or false"
	case "array", "object":
		kind = "an " + kind
	default:
		kind = "a " + kind
	}
	return fmt.Errorf("must be %s, not %s", want, kind)
}
