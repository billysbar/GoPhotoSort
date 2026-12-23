package main

import "strings"

// copyXattrs copies a file's extended attributes, where Finder keeps comments
// and tags, to dst. It returns the names of those that couldn't be copied, for
// instance because the other drive has no room for them.
func copyXattrs(src, dst string) (lost []string) {
	size, err := listXattr(src, nil)
	if err != nil || size == 0 {
		return nil // none, or a drive that doesn't have them
	}
	names := make([]byte, size)
	if size, err = listXattr(src, names); err != nil {
		return []string{"all"}
	}
	for _, name := range strings.Split(string(names[:size]), "\x00") {
		if name == "" || !copiedXattr(name) {
			continue
		}
		if copyXattr(src, dst, name) != nil {
			lost = append(lost, name)
		}
	}
	return lost
}

func copyXattr(src, dst, name string) error {
	size, err := getXattr(src, name, nil)
	if err != nil {
		return err
	}
	value := make([]byte, size)
	if size > 0 {
		if size, err = getXattr(src, name, value); err != nil {
			return err
		}
	}
	return setXattr(dst, name, value[:size])
}
