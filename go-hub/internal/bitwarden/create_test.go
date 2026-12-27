package bitwarden

import "testing"

func TestTargetFolder(t *testing.T) {
	a, b := Folder{ID: "a", Name: "Other"}, Folder{ID: "b", Name: "для агентов "}
	for name, tc := range map[string]struct {
		folders []Folder
		want    string
	}{
		"none":            {nil, ""},
		"the only one":    {[]Folder{a}, "a"},
		"by its name":     {[]Folder{a, b}, "b"},
		"nothing to pick": {[]Folder{a, {ID: "c"}}, ""},
	} {
		got, err := TargetFolder(tc.folders)
		if got.ID != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s: %q %v", name, got.ID, err)
		}
	}
}
