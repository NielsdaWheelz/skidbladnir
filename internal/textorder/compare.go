// Package textorder defines the display order shared by directory names and group labels.
package textorder

import (
	"cmp"
	"strings"
)

// Compare orders UTF-8 bytes with ASCII letters folded to lowercase.
// Raw bytes break ties, so distinct names always have a stable order.
func Compare(a, b string) int {
	for i := range min(len(a), len(b)) {
		left, right := lower(a[i]), lower(b[i])
		if left != right {
			return cmp.Compare(left, right)
		}
	}
	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}

func lower(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}
