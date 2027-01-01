package jsonedit_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/jsonedit"
)

const bom = "\xef\xbb\xbf"

func mustParse(t *testing.T, data string) *jsonedit.Document {
	t.Helper()
	doc, err := jsonedit.Parse([]byte(data))
	if err != nil {
		t.Fatalf("Parse(%q): %v", data, err)
	}
	return doc
}

// edited returns data after edit.
func edited(t *testing.T, data string, edit func(*jsonedit.Document) error) string {
	t.Helper()
	doc := mustParse(t, data)
	if err := edit(doc); err != nil {
		t.Fatalf("edit %q: %v", data, err)
	}
	return string(doc.Bytes())
}

func TestParse_LooksForAKeyGivenTwiceInEveryElement(t *testing.T) {
	_, err := jsonedit.Parse([]byte(`{"a": [{"b": 1}, 2, {"b": 1, "b": 2}]}`))

	if want := `a[2] has the key "b" more than once`; !errors.Is(err, jsonedit.ErrInvalid) || err.Error() != want {
		t.Errorf("Parse err = %v, want the ErrInvalid %s", err, want)
	}
}

// TestParse_GivesTheReasonAlone has a file with one level more.
func TestParse_TakesAFileUpTo512LevelsDeepHoweverMuchItHolds(t *testing.T) {
	mustParse(t, `{"x": `+strings.Repeat("[", 511)+strings.Repeat("]", 511)+`}`)
	mustParse(t, `{"x": [`+strings.Repeat("{}, ", 600)+`{}]}`)
}

func TestAppendMember(t *testing.T) {
	const value = `{"n":[1,{}],"s":"a: b, c"}`
	for name, tt := range map[string]struct{ before, path, key, want string }{
		"to a file on one line": {
			before: `{"a":1}` + "\n", key: "b",
			want: `{"a":1,"b":{"n":[1,{}],"s":"a: b, c"}}` + "\n",
		},
		"to a file on lines of its own": {
			before: "{\n  \"a\": 1\n}\n", key: "b",
			want: "{\n  \"a\": 1,\n  \"b\": {\n    \"n\": [\n      1,\n      {}\n    ],\n    \"s\": \"a: b, c\"\n  }\n}\n",
		},
		"to one that begins with a line of blanks": {
			before: "{\n     \n  \"a\": 1\n}\n", key: "b",
			want: "{\n     \n  \"a\": 1,\n  \"b\": {\n    \"n\": [\n      1,\n      {}\n    ],\n    \"s\": \"a: b, c\"\n  }\n}\n",
		},
		"to one with tabs, CRLF and a byte-order mark": {
			before: bom + "{\r\n\t\"a\": 1\r\n}", key: "b",
			want: bom + "{\r\n\t\"a\": 1,\r\n\t\"b\": {\r\n\t\t\"n\": [\r\n\t\t\t1,\r\n\t\t\t{}\r\n\t\t],\r\n\t\t\"s\": \"a: b, c\"\r\n\t}\r\n}",
		},
		"to an object below, on one line": {
			before: "{\n  \"a\": [{}, { \"x\": 1 }],\n  \"z\": 0\n}", path: "a.1", key: "b",
			want: "{\n  \"a\": [{}, { \"x\": 1, \"b\": {\"n\":[1,{}],\"s\":\"a: b, c\"} }],\n  \"z\": 0\n}",
		},
		"to an empty file": {
			before: "{}", key: "b",
			want: "{\n  \"b\": {\n    \"n\": [\n      1,\n      {}\n    ],\n    \"s\": \"a: b, c\"\n  }\n}",
		},
		"to an empty object below": {
			before: "{\n    \"a\": { },\n    \"z\": 0\n}", path: "a", key: "b",
			want: "{\n    \"a\": {\n        \"b\": {\n            \"n\": [\n                1,\n                {}\n            ],\n" +
				"            \"s\": \"a: b, c\"\n        }\n    },\n    \"z\": 0\n}",
		},
		"to an empty object in a file on one line": {
			before: `{"a":{}}`, path: "a", key: "b",
			want: `{"a":{"b":{"n":[1,{}],"s":"a: b, c"}}}`,
		},
		"with a key to escape": {
			before: `{"a":1}`, key: "\"b\"\\\n<\u00e9>",
			want: `{"a":1,"\"b\"\\\n<` + "\u00e9" + `>":{"n":[1,{}],"s":"a: b, c"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := edited(t, tt.before, func(doc *jsonedit.Document) error { return doc.AppendMember(tt.path, tt.key, []byte(value)) })

			if got != tt.want {
				t.Errorf("AppendMember to\n%q gives\n%q, want\n%q", tt.before, got, tt.want)
			}
		})
	}
}

func TestAppendElement(t *testing.T) {
	for name, tt := range map[string]struct{ before, path, want string }{
		"to a file on one line": {`{"a":[1]}`, "a", `{"a":[1,{"x":[2]}]}`},
		"to elements on lines of their own": {
			"{\n  \"a\": [\n    {\n      \"y\": 1\n    }\n  ]\n}", "a",
			"{\n  \"a\": [\n    {\n      \"y\": 1\n    },\n    {\n      \"x\": [\n        2\n      ]\n    }\n  ]\n}",
		},
		"to elements on one line": {
			"{\n  \"a\": [ 0, 1 ]\n}", "a",
			"{\n  \"a\": [ 0, 1, {\"x\":[2]} ]\n}",
		},
		"to an empty array": {
			"{\r\n\t\"a\": [ ]\r\n}", "a",
			"{\r\n\t\"a\": [\r\n\t\t{\r\n\t\t\t\"x\": [\r\n\t\t\t\t2\r\n\t\t\t]\r\n\t\t}\r\n\t]\r\n}",
		},
		"to an empty array in a file on one line": {`{"b":{"a":[]}}`, "b.a", `{"b":{"a":[{"x":[2]}]}}`},
	} {
		t.Run(name, func(t *testing.T) {
			got := edited(t, tt.before, func(doc *jsonedit.Document) error { return doc.AppendElement(tt.path, []byte(`{"x":[2]}`)) })

			if got != tt.want {
				t.Errorf("AppendElement to\n%q gives\n%q, want\n%q", tt.before, got, tt.want)
			}
		})
	}
}

func TestRemoveMember(t *testing.T) {
	for name, tt := range map[string]struct{ before, path, key, want string }{
		"the first":  {"{\n  \"a\": 1,\n  \"b\": [2, 3],\n  \"c\": 4\n}\n", "", "a", "{\n  \"b\": [2, 3],\n  \"c\": 4\n}\n"},
		"the middle": {"{\n  \"a\": 1,\n  \"b\": [2, 3],\n  \"c\": 4\n}\n", "", "b", "{\n  \"a\": 1,\n  \"c\": 4\n}\n"},
		"the last":   {"{\n  \"a\": 1,\n  \"b\": [2, 3],\n  \"c\": 4\n}\n", "", "c", "{\n  \"a\": 1,\n  \"b\": [2, 3]\n}\n"},
		"the only one": {
			bom + "{\r\n\t\"a\": 1\r\n}\r\n", "", "a", bom + "{}\r\n",
		},
		"one below":               {`{ "x": [ { "a" : "}, {" , "b" : 1 } ] }`, "x.0", "a", `{ "x": [ { "b" : 1 } ] }`},
		"one after a longer key":  {`{"ab":1,"a":2}`, "", "a", `{"ab":1}`},
		"one in another case":     {`{"A":1,"a":2}`, "", "a", `{"A":1}`},
		"one spelled with escape": {`{"\u0061":1,"b":2}`, "", "a", `{"b":2}`},
	} {
		t.Run(name, func(t *testing.T) {
			got := edited(t, tt.before, func(doc *jsonedit.Document) error { return doc.RemoveMember(tt.path, tt.key) })

			if got != tt.want {
				t.Errorf("RemoveMember(%q) from\n%q gives\n%q, want\n%q", tt.key, tt.before, got, tt.want)
			}
		})
	}
}

func TestRemoveElement(t *testing.T) {
	const three = "{\n  \"a\": [\n    \"]\",\n    {\"x\": [1, 2]},\n    3\n  ]\n}"
	for name, tt := range map[string]struct {
		before string
		index  int
		want   string
	}{
		"the first":    {three, 0, "{\n  \"a\": [\n    {\"x\": [1, 2]},\n    3\n  ]\n}"},
		"the middle":   {three, 1, "{\n  \"a\": [\n    \"]\",\n    3\n  ]\n}"},
		"the last":     {three, 2, "{\n  \"a\": [\n    \"]\",\n    {\"x\": [1, 2]}\n  ]\n}"},
		"the only one": {"{\n  \"a\": [\n    1\n  ]\n}", 0, "{\n  \"a\": []\n}"},
	} {
		t.Run(name, func(t *testing.T) {
			got := edited(t, tt.before, func(doc *jsonedit.Document) error { return doc.RemoveElement("a", tt.index) })

			if got != tt.want {
				t.Errorf("RemoveElement(%d) from\n%q gives\n%q, want\n%q", tt.index, tt.before, got, tt.want)
			}
		})
	}
}

func TestSet(t *testing.T) {
	const before = bom + "{ \"a\" : [ 1 , {\"b\" :  \"old, }\" } ],\r\n\t\"\\u0063\": null }\r\n"
	for path, want := range map[string]string{
		"a":     bom + "{ \"a\" : {\"n\": 1},\r\n\t\"\\u0063\": null }\r\n",
		"a.0":   bom + "{ \"a\" : [ {\"n\": 1} , {\"b\" :  \"old, }\" } ],\r\n\t\"\\u0063\": null }\r\n",
		"a.1.b": bom + "{ \"a\" : [ 1 , {\"b\" :  {\"n\": 1} } ],\r\n\t\"\\u0063\": null }\r\n",
		"c":     bom + "{ \"a\" : [ 1 , {\"b\" :  \"old, }\" } ],\r\n\t\"\\u0063\": {\"n\": 1} }\r\n",
	} {
		got := edited(t, before, func(doc *jsonedit.Document) error { return doc.Set(path, []byte(`{"n": 1}`)) })

		if got != want {
			t.Errorf("Set(%s) in\n%q gives\n%q, want\n%q", path, before, got, want)
		}
	}
}

func TestAppendAndRemove_UndoEachOther(t *testing.T) {
	const value = `{"x":[1,{"y":2}]}`
	for before, after := range map[string]string{
		`{"m":{"a":1},"l":[1]}`: "", `{ "m" : { "a" : 1 } , "l" : [ 1 ] }`: "", `{"m":{},"l":[]}`: "",
		"{\n  \"m\": {\n    \"a\": 1\n  },\n  \"l\": [\n    1\n  ]\n}\n":     "",
		bom + "{\r\n\t\"m\": {\"a\": 1},\r\n\t\"l\": [1, 2,\r\n\t\t3]\r\n}":  "",
		"{\"m\": {\"a\": 1}, \"l\": [{\n  \"a\": 1\n}, {\n  \"a\": 2\n}]\n}": "",
		"\n\n{\"m\":\n{\"a\"\n:1},\"l\":[\n1]}":                              "",
		"{\n  \"m\": {\n    \"a\": 1 },\n  \"l\": [\n    1\t] }":             "",
		"{\n  \"m\": { },\n  \"l\": [\n  ]\n}":                               "{\n  \"m\": {},\n  \"l\": []\n}",
	} {
		if after == "" {
			after = before
		}
		doc := mustParse(t, before)
		for _, edit := range []func() error{
			func() error { return doc.AppendMember("", "b", []byte(value)) },
			func() error { return doc.AppendMember("m", "b", []byte(value)) },
			func() error { return doc.AppendElement("l", []byte(value)) },
			func() error { return doc.RemoveElement("l", len(doc.Get("l").Array())-1) },
			func() error { return doc.RemoveMember("m", "b") },
			func() error { return doc.RemoveMember("", "b") },
		} {
			if err := edit(); err != nil {
				t.Fatalf("edit %q: %v", before, err)
			}
			mustParse(t, string(doc.Bytes()))
		}

		if got := string(doc.Bytes()); got != after {
			t.Errorf("adding to and removing from\n%q gives\n%q, want\n%q", before, got, after)
		}
	}
}

func TestDocument_RefusesAnEditOfWhatIsNotThere(t *testing.T) {
	const before = `{"a":[1,2],"b":{"c":3},"d":null}`
	for want, edit := range map[string]func(*jsonedit.Document) error{
		"set x: there is no value there":        func(d *jsonedit.Document) error { return d.Set("x", []byte("1")) },
		"set a.2: there is no value there":      func(d *jsonedit.Document) error { return d.Set("a.2", []byte("1")) },
		"d is not an object or an array":        func(d *jsonedit.Document) error { return d.AppendMember("d", "x", []byte("1")) },
		"b.c is not an object or an array":      func(d *jsonedit.Document) error { return d.AppendElement("b.c", []byte("1")) },
		"x is not an object or an array":        func(d *jsonedit.Document) error { return d.RemoveMember("x", "y") },
		"a.0 is not an object or an array":      func(d *jsonedit.Document) error { return d.RemoveElement("a.0", 0) },
		"remove b.x: there is no such member":   func(d *jsonedit.Document) error { return d.RemoveMember("b", "x") },
		"remove a.2: there is no such element":  func(d *jsonedit.Document) error { return d.RemoveElement("a", 2) },
		"remove a.-1: there is no such element": func(d *jsonedit.Document) error { return d.RemoveElement("a", -1) },
	} {
		doc := mustParse(t, before)

		err := edit(doc)
		if err == nil || !strings.HasPrefix(err.Error(), want) || string(doc.Bytes()) != before {
			t.Errorf("error\n%v\nwant\n%s\nand the document as it was, not\n%s", err, want, doc.Bytes())
		}
	}
}
