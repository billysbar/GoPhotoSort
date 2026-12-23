package main

import "testing"

func TestJerusalemDoesNotIncludeBethlehem(t *testing.T) {
	ses := newSession()
	ses.hermetic(t)
	if got, err := ses.getLocationFromCoordinates(31.7767, 35.2345); err != nil || got.String() != "jerusalem, israel" {
		t.Errorf("Jerusalem = %q, %v", got, err)
	}
	if got, err := ses.getLocationFromCoordinates(31.7054, 35.2024); err == nil {
		t.Errorf("Bethlehem = %q, want it left to the online lookup", got)
	}
}
