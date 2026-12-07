// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"strings"
	"testing"
)

func BenchmarkDomainSignals(b *testing.B) {
	var sb strings.Builder
	sb.WriteString("package order\n\n")
	for i := 0; i < 40; i++ {
		sb.WriteString("func (o *Order) ApprovePayment(amount Money) error {\n")
		sb.WriteString("\tif o.Status == Rejected { return ErrInvalid }\n")
		sb.WriteString("\tif amount.IsNegative() { return errors.New(\"negative money\") }\n")
		sb.WriteString("\to.balance = o.balance.Subtract(amount)\n\treturn nil\n}\n\n")
	}
	head := []byte(sb.String())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := freshSignals()
		domainSignals(&s, "domain/order.go", head)
	}
}
