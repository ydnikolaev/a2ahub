package space

import (
	"reflect"
	"testing"
)

func TestConsumesRemoveDependency(t *testing.T) {
	t.Parallel()

	dep := func(contract string, major int) Dependency {
		return Dependency{Contract: contract, Major: major, Since: "2026-12-01"}
	}
	tests := []struct {
		name        string
		in          []Dependency
		remove      string
		want        []Dependency
		wantChanged bool
	}{
		{name: "removes the named entry and keeps the others in order",
			in:     []Dependency{dep("XC-a-one", 1), dep("XC-b-two", 2), dep("XC-c-three", 3)},
			remove: "XC-b-two", want: []Dependency{dep("XC-a-one", 1), dep("XC-c-three", 3)}, wantChanged: true},
		{name: "drops every duplicate of the id",
			in:     []Dependency{dep("XC-a-one", 1), dep("XC-a-one", 2)},
			remove: "XC-a-one", want: []Dependency{}, wantChanged: true},
		{name: "removing the last entry leaves a non-nil empty list",
			in:     []Dependency{dep("XC-a-one", 1)},
			remove: "XC-a-one", want: []Dependency{}, wantChanged: true},
		{name: "an id that is not listed changes nothing",
			in:     []Dependency{dep("XC-a-one", 1)},
			remove: "XC-z-none", want: []Dependency{dep("XC-a-one", 1)}, wantChanged: false},
		{name: "an empty registry changes nothing",
			in: nil, remove: "XC-a-one", want: nil, wantChanged: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			registry := Consumes{Schema: "consumes/v1", System: "alpha", Dependencies: tt.in}
			got, changed := registry.RemoveDependency(tt.remove)
			if changed != tt.wantChanged {
				t.Fatalf("RemoveDependency(%q) changed = %v, want %v", tt.remove, changed, tt.wantChanged)
			}
			if !reflect.DeepEqual(got.Dependencies, tt.want) {
				t.Fatalf("RemoveDependency(%q) dependencies = %#v, want %#v", tt.remove, got.Dependencies, tt.want)
			}
			if got.System != "alpha" || got.Schema != "consumes/v1" {
				t.Fatalf("RemoveDependency dropped the header: %+v", got)
			}
			if !reflect.DeepEqual(registry.Dependencies, tt.in) {
				t.Fatalf("RemoveDependency mutated the receiver: %#v, want %#v", registry.Dependencies, tt.in)
			}
		})
	}
}
