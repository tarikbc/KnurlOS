package storage

import (
	"crypto/rand"
	"fmt"
	"math/big"
)

func ValidGroup(s string) bool {
	if len(s) != 6 {
		return false
	}
	sum := 0
	for i := 0; i < 6; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
		v := int(s[i] - '0')
		if i%2 == 0 {
			v *= 2
			if v > 9 {
				v -= 9
			}
		}
		sum += v
	}
	return sum%10 == 0
}
func validPaper(p []byte) bool {
	if len(p) != 48 {
		return false
	}
	for i := 0; i < 48; i += 6 {
		if !ValidGroup(string(p[i : i+6])) {
			return false
		}
	}
	return true
}
func NewPaper() (result [8]string, err error) {
	for i := range result {
		n, e := rand.Int(rand.Reader, big.NewInt(100000))
		if e != nil {
			return [8]string{}, e
		}
		part := fmt.Sprintf("%05d", n.Int64())
		for digit := '0'; digit <= '9'; digit++ {
			g := part + string(digit)
			if ValidGroup(g) {
				result[i] = g
				break
			}
		}
	}
	return
}
