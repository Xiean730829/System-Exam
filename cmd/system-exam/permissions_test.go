package main

import (
	"strings"
	"testing"
)

func TestOfficialRosterInput(t *testing.T) {
	members, err := readOfficialRoster(strings.NewReader("\ufeff学号,姓名\r\n202601,王同学\r\n202602,李同学\r\n"))
	if err != nil || len(members) != 2 || members[0].Number != "202601" {
		t.Fatalf("UTF-8 CSV: %v %v", members, err)
	}
	for _, input := range []string{
		"姓名,学号\n王同学,202601\n",
		"学号,姓名\n202601,王同学\n202601,李同学\n",
		"学号,姓名\n202601,\n",
		"学号,姓名\n",
	} {
		if _, err := readOfficialRoster(strings.NewReader(input)); err == nil {
			t.Fatalf("接收无效名单: %q", input)
		}
	}
}
