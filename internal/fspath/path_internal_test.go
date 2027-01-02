package fspath

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/dsj7419/loadline/internal/vartest"
)

// Were the path given back as it was written, the checks would judge the wrong
// folders. Their messages name the path, so the reason comes without it.
func TestResolved_GivesTheReasonWhenTheFileSystemCannotSay(t *testing.T) {
	path := t.TempDir()
	vartest.Set(t, &finalPath, func(string) (string, error) { return "", errors.New("the file system cannot say") })

	got, err := Resolved(path)

	if got != "" || err == nil || err.Error() != "the file system cannot say" {
		t.Errorf("Resolved = %q, %v; want the reason alone", got, err)
	}
}

func TestPlace_IsNoneWhereTheFileSystemCannotSay(t *testing.T) {
	path := t.TempDir()
	known := Place(path)
	vartest.Set(t, &finalPath, func(string) (string, error) { return "", errors.New("the file system cannot say") })

	if got := Place(path); known == "" || got != "" {
		t.Errorf("Place = %q, and %q where the system cannot say; want a path, and none", known, got)
	}
}

func TestFileID_FormsNeverCompareEqual(t *testing.T) {
	const volume, index = 0x5eed, 0x0003_0000_0000_002a
	var low [16]byte
	binary.LittleEndian.PutUint64(low[:8], index)
	full, byIndex := FullFileID(volume, low), indexFileID(volume, index)
	if full.volume != byIndex.volume || full.id != byIndex.id {
		t.Fatalf("FullFileID = %+v and indexFileID = %+v hold different numbers, so the test proves nothing", full, byIndex)
	}

	if full == byIndex {
		t.Errorf("a full ID equals an index ID of the same numbers: %+v", full)
	}
	if full != FullFileID(volume, low) || byIndex != indexFileID(volume, index) {
		t.Errorf("an ID made again from the same numbers differs from itself: %+v, %+v", full, byIndex)
	}
	for _, id := range []FileID{full, byIndex, FullFileID(0, [16]byte{}), indexFileID(0, 0)} {
		if id == (FileID{}) {
			t.Errorf("%+v equals the zero FileID", id)
		}
	}
}
