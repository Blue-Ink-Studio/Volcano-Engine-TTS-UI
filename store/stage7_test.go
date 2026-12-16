package store

import (
	"path/filepath"
	"testing"
)

// 本文件覆盖 STAGE7:删除 voices.resource_id。
//
// 背景:资源 ID 的唯一事实来源是渠道凭据 scope.resource_id。音色级那一列是
// STAGE6 之前的遗留,却被请求路径用来覆盖渠道配置 —— 老音色带着 seed-icl-2.0
// 会把已改成普通线路的渠道打回复刻线路,上游直接 55000000。

// TestStage7DropsVoiceResourceIDColumn 把库退回 v7(voices 带 resource_id),
// 重开后断言该列消失、既有音色不被清空。
func TestStage7DropsVoiceResourceIDColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stage7.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	chID, err := s.ChannelInsert(Channel{
		Name: "huoshan", Provider: "volcano",
		CredentialsJSON: `{"api_key":"k","scope":{"resource_id":"seed-tts-2.0"}}`, Status: 1, Weight: 1,
	})
	if err != nil {
		t.Fatalf("insert channel: %v", err)
	}

	// 造 v7 形态:加回 resource_id 列 + 一条带老值的音色,并把版本退到 7
	if _, err := s.DB().Exec(`ALTER TABLE voices ADD COLUMN resource_id TEXT NOT NULL DEFAULT ''`); err != nil {
		t.Fatalf("add legacy column: %v", err)
	}
	if _, err := s.DB().Exec(
		`INSERT INTO voices (channel_id,name,speaker,resource_id) VALUES (?, 'chun','S_legacy','seed-icl-2.0')`, chID); err != nil {
		t.Fatalf("insert voice: %v", err)
	}
	if _, err := s.DB().Exec(`DELETE FROM schema_version`); err != nil {
		t.Fatalf("rewind: %v", err)
	}
	if _, err := s.DB().Exec(`INSERT INTO schema_version (version) VALUES (7)`); err != nil {
		t.Fatalf("set v7: %v", err)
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
		`SELECT COUNT(*) FROM pragma_table_info('voices') WHERE name = 'resource_id'`).Scan(&n); err != nil {
		t.Fatalf("pragma: %v", err)
	}
	if n != 0 {
		t.Fatal("voices.resource_id 应被删除,仍然存在")
	}

	// 删列不能顺手删数据:音色行必须还在
	count, err := s2.VoiceCount()
	if err != nil {
		t.Fatalf("voice count: %v", err)
	}
	if count != 1 {
		t.Fatalf("删列不应清空音色,实际 count=%d", count)
	}
	if got := s2.currentSchemaVersion(); got != schemaVersion {
		t.Fatalf("schema_version = %d, want %d", got, schemaVersion)
	}
}

// TestStage7VoiceInsertWithoutResourceID 确认新写入路径不再需要该字段。
func TestStage7VoiceInsertWithoutResourceID(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "stage7-insert.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = s.Close() }()

	chID, err := s.ChannelInsert(Channel{
		Name: "huoshan", Provider: "volcano",
		CredentialsJSON: `{"api_key":"k","scope":{"resource_id":"seed-icl-2.0"}}`, Status: 1, Weight: 1,
	})
	if err != nil {
		t.Fatalf("insert channel: %v", err)
	}
	if _, err := s.VoiceInsert(Voice{ChannelID: &chID, Name: "chun", Speaker: "S_abc", Enabled: true}); err != nil {
		t.Fatalf("insert voice: %v", err)
	}
	v, err := s.VoiceGetByName("chun")
	if err != nil {
		t.Fatalf("get voice: %v", err)
	}
	if v.Speaker != "S_abc" {
		t.Fatalf("speaker = %q", v.Speaker)
	}
}
