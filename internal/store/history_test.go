package store

import (
	"fmt"
	"testing"
)

// openTestStore 开一个临时数据库（不动真实库）。
func openTestStore(t *testing.T) *Store {
	t.Helper()
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	s, err := Open()
	if err != nil {
		t.Fatalf("打开临时库失败: %v", err)
	}
	// 必须关掉，否则临时目录清理时文件还开着，测试会被判失败。
	t.Cleanup(func() { s.Close() })
	return s
}

// seedHistory 写入 n 条历史，时间逐条递增（第一条最早）。
func seedHistory(t *testing.T, s *Store, n int) {
	t.Helper()
	for i := 1; i <= n; i++ {
		_, err := s.db.Exec(`INSERT INTO deploy_history
			(app_id, app_name, jar_name, server_ip, status, deployed_at, duration_ms, startup_ms)
			VALUES (?,?,?,?,?,?,?,?)`,
			i, fmt.Sprintf("应用%d", i), "app.jar", "192.0.2.101", "success",
			fmt.Sprintf("2026-01-%02d 10:00:00", i%28+1), 1000+i, 0)
		if err != nil {
			t.Fatalf("写入第 %d 条历史失败: %v", i, err)
		}
	}
}

// TestListHistoryPagePaging 每页 10 条，翻页不重不漏。
func TestListHistoryPagePaging(t *testing.T) {
	s := openTestStore(t)
	seedHistory(t, s, 25)

	p1, err := s.ListHistoryPage(1, HistoryPageSize, HistoryOrderTimeDesc)
	if err != nil {
		t.Fatalf("取第 1 页失败: %v", err)
	}
	if p1.Total != 25 {
		t.Fatalf("Total = %d，期望 25", p1.Total)
	}
	if len(p1.Items) != 10 {
		t.Fatalf("第 1 页 %d 条，期望 10", len(p1.Items))
	}

	p2, err := s.ListHistoryPage(2, HistoryPageSize, HistoryOrderTimeDesc)
	if err != nil {
		t.Fatalf("取第 2 页失败: %v", err)
	}
	if len(p2.Items) != 10 {
		t.Fatalf("第 2 页 %d 条，期望 10", len(p2.Items))
	}

	p3, err := s.ListHistoryPage(3, HistoryPageSize, HistoryOrderTimeDesc)
	if err != nil {
		t.Fatalf("取第 3 页失败: %v", err)
	}
	if len(p3.Items) != 5 {
		t.Fatalf("第 3 页 %d 条，期望 5（25 条的最后一页）", len(p3.Items))
	}

	// 越界页：空，但 Total 仍然是真实总数。
	p4, err := s.ListHistoryPage(4, HistoryPageSize, HistoryOrderTimeDesc)
	if err != nil {
		t.Fatalf("取第 4 页失败: %v", err)
	}
	if len(p4.Items) != 0 {
		t.Fatalf("第 4 页 %d 条，期望 0", len(p4.Items))
	}
	if p4.Total != 25 {
		t.Fatalf("越界页的 Total = %d，期望 25", p4.Total)
	}

	// 三页合起来 25 条，且没有重复。
	seen := map[int]bool{}
	for _, p := range []HistoryPage{p1, p2, p3} {
		for _, it := range p.Items {
			if seen[it.ID] {
				t.Fatalf("第 %d 条历史在两页里重复出现了", it.ID)
			}
			seen[it.ID] = true
		}
	}
	if len(seen) != 25 {
		t.Fatalf("三页合起来 %d 条，期望 25", len(seen))
	}
}

// TestListHistoryPageDescending 最新的必须在最前面。
func TestListHistoryPageDescending(t *testing.T) {
	s := openTestStore(t)
	seedHistory(t, s, 12)

	p, err := s.ListHistoryPage(1, HistoryPageSize, HistoryOrderTimeDesc)
	if err != nil {
		t.Fatalf("取第 1 页失败: %v", err)
	}
	for i := 1; i < len(p.Items); i++ {
		if p.Items[i-1].DeployedAt < p.Items[i].DeployedAt {
			t.Fatalf("第 %d 条(%s) 比第 %d 条(%s) 更早 —— 不是倒序",
				i, p.Items[i-1].DeployedAt, i+1, p.Items[i].DeployedAt)
		}
	}
}

// TestListHistoryPageDefaultSize pageSize 传 0 时用默认的每页 10 条。
func TestListHistoryPageDefaultSize(t *testing.T) {
	s := openTestStore(t)
	seedHistory(t, s, 25)

	p, err := s.ListHistoryPage(1, 0, HistoryOrderTimeDesc)
	if err != nil {
		t.Fatalf("取第 1 页失败: %v", err)
	}
	if p.PageSize != HistoryPageSize {
		t.Fatalf("PageSize = %d，期望 %d", p.PageSize, HistoryPageSize)
	}
	if len(p.Items) != HistoryPageSize {
		t.Fatalf("第 1 页 %d 条，期望 %d", len(p.Items), HistoryPageSize)
	}
}

// TestListHistoryPageOrderFollowsTime id 顺序和时间顺序不一致时，以时间为准。
//
// 这是「倒序」的本意：老库里可能有手工插入的行，
// 只按 id 倒序会让它排在错误的位置。
func TestListHistoryPageOrderFollowsTime(t *testing.T) {
	s := openTestStore(t)

	// 先写一条"老"的（id 小、时间早），再写一条"新"的（id 大、时间晚）。
	_, err := s.db.Exec(`INSERT INTO deploy_history
		(app_name, status, deployed_at) VALUES ('旧','success','2026-01-01 00:00:00')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.db.Exec(`INSERT INTO deploy_history
		(app_name, status, deployed_at) VALUES ('新','success','2026-12-31 23:59:59')`)
	if err != nil {
		t.Fatal(err)
	}

	p, err := s.ListHistoryPage(1, HistoryPageSize, HistoryOrderTimeDesc)
	if err != nil {
		t.Fatalf("取第 1 页失败: %v", err)
	}
	if len(p.Items) != 2 {
		t.Fatalf("取到 %d 条，期望 2", len(p.Items))
	}
	if p.Items[0].AppName != "新" {
		t.Fatalf("第一条是 %q，期望 %q（时间新的必须在前）", p.Items[0].AppName, "新")
	}
}

// TestListHistoryPageEmpty 空库也要正常返回，不能报错。
func TestListHistoryPageEmpty(t *testing.T) {
	s := openTestStore(t)

	p, err := s.ListHistoryPage(1, HistoryPageSize, HistoryOrderTimeDesc)
	if err != nil {
		t.Fatalf("空库取页失败: %v", err)
	}
	if p.Total != 0 || len(p.Items) != 0 {
		t.Fatalf("空库返回 Total=%d %d 条，期望都是 0", p.Total, len(p.Items))
	}
}
