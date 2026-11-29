package config

import (
	"fmt"
	"net"
)

// ParseCIDR преобразует строковое значение в формате CIDR
// (например, "192.168.1.0/24") в тип *net.IPNet.
// Если передана пустая строка, результат будет nil.
func ParseCIDR(s string) (*net.IPNet, error) {
	if s == "" {
		return nil, nil
	}

	_, v, err := net.ParseCIDR(s)
	if err == nil {
		return v, nil
	}

	return nil, fmt.Errorf("invalid cidr %q: %w", s, err)
}
