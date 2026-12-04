package api

import "strings"

const ReviewDiffBaseCapability = "checkout-diff-base"

func ValidDiffBase(base string) bool {
	return base == "" || base == "automatic" || base == "list" ||
		len(base) <= 4096 && (strings.HasPrefix(base, "refs/heads/") || strings.HasPrefix(base, "refs/remotes/"))
}
