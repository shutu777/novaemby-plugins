package main

import (
	"testing"
)

func testApp(t *testing.T) *application {
	t.Helper()
	store, zone := testStore(t)
	return &application{store: store, clk: newClock(zone.String())}
}

func TestResolveUserByLocalKey(t *testing.T) {
	a := testApp(t)
	if err := a.store.UpsertUser("u-nova-1", "Alice", false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if got := a.resolveUserID(nil, "u-nova-1"); got != "u-nova-1" {
		t.Fatalf("本地主键应原样返回，得到 %q", got)
	}
	// 第二次走内存缓存。
	if got := a.resolveUserID(nil, "u-nova-1"); got != "u-nova-1" {
		t.Fatalf("缓存命中失败，得到 %q", got)
	}
}

func TestResolveUserByExternalIDAlias(t *testing.T) {
	a := testApp(t)
	if err := a.store.UpsertUser("u-nova-1", "Alice", false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := a.store.AliasUser("ext-9f2", "u-nova-1"); err != nil {
		t.Fatalf("alias: %v", err)
	}
	if got := a.resolveUserID(nil, "ext-9f2"); got != "u-nova-1" {
		t.Fatalf("对外 ID 应映射到账号主键，得到 %q", got)
	}
}

func TestResolveUserByNameFallback(t *testing.T) {
	a := testApp(t)
	if err := a.store.UpsertUser("u-nova-1", "Alice", false); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// 外部系统把用户名当 ID 传（大小写、空白不同也算）。
	if got := a.resolveUserID(nil, "  alice "); got != "u-nova-1" {
		t.Fatalf("按名字映射失败，得到 %q", got)
	}
	// 映射会写进 UserAlias，之后查询不再依赖名字匹配。
	if uid, ok, err := a.store.LookupAlias("  alice "); err != nil || !ok || uid != "u-nova-1" {
		t.Fatalf("别名未落库: uid=%q ok=%v err=%v", uid, ok, err)
	}
}

func TestResolveUserUnknownStaysUnchanged(t *testing.T) {
	a := testApp(t)
	if got := a.resolveUserID(nil, "nobody"); got != "nobody" {
		t.Fatalf("未知 ID 应原样返回，得到 %q", got)
	}
}

func TestFindUserIDByNameAmbiguous(t *testing.T) {
	a := testApp(t)
	for _, u := range []struct{ id, name string }{{"u1", "Bob"}, {"u2", "bob"}} {
		if err := a.store.UpsertUser(u.id, u.name, false); err != nil {
			t.Fatalf("upsert: %v", err)
		}
	}
	if id, ok, err := a.store.FindUserIDByName("bob"); err != nil || ok {
		t.Fatalf("重名不应映射: id=%q ok=%v err=%v", id, ok, err)
	}
}

func TestAliasIgnoresSameIDAndEmpty(t *testing.T) {
	a := testApp(t)
	if err := a.store.AliasUser("u1", "u1"); err != nil {
		t.Fatalf("alias 同值: %v", err)
	}
	if err := a.store.AliasUser("", "u1"); err != nil {
		t.Fatalf("alias 空值: %v", err)
	}
	if aliases, err := a.store.Aliases(); err != nil || len(aliases) != 0 {
		t.Fatalf("不应写入别名: %v %v", aliases, err)
	}
}
