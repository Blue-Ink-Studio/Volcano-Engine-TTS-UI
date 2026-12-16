package store

import (
	"path/filepath"
	"testing"
)

// 本文件覆盖 STAGE8:users.force_pw_change(初始密码必须由用户自己改掉)。
//
// 背景:管理员建号时替他设密码,管理员自己就知道这颗密码 —— 该账号名下的调用
// 无法归因到用户本人。这个标记让"别人给的密码"只够登录,不够用系统。

// TestStage8AddsForcePWColumn 把库退回 v8(无该列),重开后断言列被补上、既有用户不受影响。
func TestStage8AddsForcePWColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stage8.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	id, err := s.UserInsert(User{Name: "legacy", PasswordHash: "x"})
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	// 造 v8 形态:去掉该列 + 版本退回 8
	if _, err := s.DB().Exec(`ALTER TABLE users DROP COLUMN force_pw_change`); err != nil {
		t.Fatalf("drop column: %v", err)
	}
	if _, err := s.DB().Exec(`DELETE FROM schema_version`); err != nil {
		t.Fatalf("rewind: %v", err)
	}
	if _, err := s.DB().Exec(`INSERT INTO schema_version (version) VALUES (8)`); err != nil {
		t.Fatalf("set v8: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = s2.Close() }()

	var n int
	if err := s2.DB().QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('users') WHERE name = 'force_pw_change'`).Scan(&n); err != nil {
		t.Fatalf("pragma: %v", err)
	}
	if n != 1 {
		t.Fatal("users.force_pw_change 应被补上")
	}
	u, err := s2.UserGet(id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.ForcePWChange {
		t.Fatal("补列默认应为 0,老用户不该被强制改密")
	}
	if got := s2.currentSchemaVersion(); got != schemaVersion {
		t.Fatalf("schema_version = %d, want %d", got, schemaVersion)
	}
}

// TestStage8SetPasswordWithForce 覆盖两条写入路径的语义。
func TestStage8SetPasswordWithForce(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "stage8-set.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = s.Close() }()

	id, err := s.UserInsert(User{Name: "bob", PasswordHash: "admin-given", ForcePWChange: true})
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	u, err := s.UserGet(id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !u.ForcePWChange {
		t.Fatal("建号时带密码应标记为待改密")
	}

	// 用户自助改密:标记清零
	if _, err := s.UserSetPassword(id, "user-chosen"); err != nil {
		t.Fatalf("set password: %v", err)
	}
	u, err = s.UserGet(id)
	if err != nil {
		t.Fatalf("get after change: %v", err)
	}
	if u.ForcePWChange {
		t.Fatal("用户自己改密后标记应清零")
	}

	// 管理员重置:标记重新置位
	if _, err := s.UserSetPasswordWithForce(id, "reset-by-admin", true); err != nil {
		t.Fatalf("reset password: %v", err)
	}
	u, err = s.UserGet(id)
	if err != nil {
		t.Fatalf("get after reset: %v", err)
	}
	if !u.ForcePWChange {
		t.Fatal("管理员重置密码后应重新要求改密")
	}
}
