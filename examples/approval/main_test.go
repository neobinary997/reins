package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
)

func TestApprovalCommands(t *testing.T) {
	for _, tc := range []struct{ decision, reply, count string }{
		{"approve", "模拟预约成功", "工具执行 1 次"},
		{"reject", "已拒绝预约", "工具执行 0 次"},
	} {
		t.Run(tc.decision, func(t *testing.T) {
			dir := t.TempDir()
			ctx := context.Background()
			command := func(args ...string) string {
				t.Helper()
				out, err := run(ctx, dir, args)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			id := command("start")
			request := command("inspect", id)
			if !strings.Contains(request, `reserve_book，参数 {"title":"星图手册"}`) {
				t.Fatalf("missing approval details: %s", request)
			}
			if _, err := run(ctx, dir, []string{"continue", id}); !errors.Is(err, reins.ErrInvalidCheckpoint) {
				t.Fatalf("approval bypass: %v", err)
			}
			next := command(tc.decision, id)
			if _, err := run(ctx, dir, []string{tc.decision, id}); !errors.Is(err, reins.ErrCheckpointUnavailable) {
				t.Fatalf("duplicate decision: %v", err)
			}
			if !strings.Contains(command("inspect", next), "已结束") {
				t.Fatal("missing step handoff")
			}
			got := command("continue", next)
			if !strings.Contains(got, tc.reply) || !strings.Contains(got, tc.count) {
				t.Fatal(got)
			}
		})
	}
}
