package main

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var semverPattern = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

type parsedSemver struct {
	Core [3]int
	Pre  []string
}

func parseSemver(value string) (parsedSemver, bool) {
	match := semverPattern.FindStringSubmatch(strings.TrimSpace(value))
	if match == nil {
		return parsedSemver{}, false
	}
	var result parsedSemver
	for i := range result.Core {
		var err error
		result.Core[i], err = strconv.Atoi(match[i+1])
		if err != nil || (len(match[i+1]) > 1 && match[i+1][0] == '0') {
			return parsedSemver{}, false
		}
	}
	if match[4] != "" {
		result.Pre = strings.Split(match[4], ".")
		for _, identifier := range result.Pre {
			if identifier == "" {
				return parsedSemver{}, false
			}
		}
	}
	return result, true
}

func CompareSemver(left, right string) int {
	a, okA := parseSemver(left)
	b, okB := parseSemver(right)
	if !okA || !okB {
		return strings.Compare(left, right)
	}
	return compareParsed(a, b)
}

func compareParsed(a, b parsedSemver) int {
	if order := slices.Compare(a.Core[:], b.Core[:]); order != 0 {
		return order
	}
	if len(a.Pre) == 0 || len(b.Pre) == 0 {
		return cmp.Compare(len(b.Pre), len(a.Pre)) // Stable releases sort last.
	}
	return slices.CompareFunc(a.Pre, b.Pre, func(left, right string) int {
		x, errX := strconv.Atoi(left)
		y, errY := strconv.Atoi(right)
		if errX == nil && errY == nil {
			return cmp.Compare(x, y)
		}
		if errX == nil {
			return -1
		}
		if errY == nil {
			return 1
		}
		return strings.Compare(left, right)
	})
}
