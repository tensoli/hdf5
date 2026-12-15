package schema

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tensoli/hdf5/internal/format"
)

func TestScaleConstraints(t *testing.T) {
	for _, text := range []string{
		`{"kind":"group","scale":"clock"}`,
		`{"kind":"attribute","axes":[]}`,
		`{"shape":null,"axes":[]}`,
		`{"shape":[1,2],"axes":[{}]}`,
		`{"scale":true}`,
		`{"axes":[{"label":0}]}`,
		`{"axes":[{"name":"x"}]}`,
		`{"axes":[{"scales":"x"}]}`,
		`{"axes":[{"scales":["x"]}]}`,
		`{"axes":[{"scales":["/x","/x"]}]}`,
		`{"scale":"x","axes":[{"scales":["/y"]}]}`,
	} {
		var doc map[string]any
		if err := json.Unmarshal([]byte(text), &doc); err != nil {
			t.Fatal(err)
		}
		if _, err := Compile(doc); err == nil {
			t.Fatal("accepted", text)
		}
	}
}

func TestScalePlanning(t *testing.T) {
	const text = `{"required":["data","x"],"properties":{
		"x":{"dtype":"float64","shape":[2],"scale":"x"},
		"data":{"dtype":"int32","shape":[2],"axes":[{"scales":["/x"]}]}
	}}`
	s := compile(t, text)
	if _, err := s.Begin(nil, Inputs{}); !errors.Is(err, format.ErrUnsupported) {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		strings.Replace(text, `"/x"`, `"/missing"`, 1),
		strings.Replace(text, `,"scale":"x"`, "", 1),
		strings.Replace(text, `"/x"`, `"/x","/alias"`, 1),
		strings.Replace(text, `"scale":"x"`, `"scale":"x","attributes":{"required":["NAME"],"properties":{"NAME":{"shape":[],"dtype":"string"}}}`, 1),
	} {
		s := compile(t, invalid)
		_, err := s.Plan(Inputs{Links: map[string]format.LinkTarget{"/alias": {Hard: "/x"}}})
		if !errors.Is(err, format.ErrInvalid) || !(strings.Contains(err.Error(), "/data") || strings.Contains(err.Error(), "/x")) {
			t.Fatal(invalid, err)
		}
	}
}
