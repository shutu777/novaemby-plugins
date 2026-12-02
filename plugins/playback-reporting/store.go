package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Store 是插件自己的 PlaybackActivity 数据库。
// 表结构与列名和 Emby「Playback Reporting」完全一致，导出的 TSV 可以直接互相导入。
type Store struct {
	db   *sql.DB
	path string
	zone *time.Location

	writeMu sync.Mutex
}

type activityFilter struct {
	UserID   string
	ItemType string
	Search   string
	From     time.Time
	To       time.Time
	Page     int
	Size     int
	Sort     string
	MinSec   int64
}

func OpenStore(path string, zone *time.Location) (*Store, error) {
	if zone == nil {
		zone = time.Local
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.ToSlash(path) + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// modernc sqlite 单写者；限制为 1 条连接可以避免 SQLITE_BUSY 抖动。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db, path: path, zone: zone}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) stamp(t time.Time) string { return t.In(s.zone).Format(dateLayout) }

func (s *Store) migrate() error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS PlaybackActivity (
			DateCreated TEXT NOT NULL,
			UserId TEXT,
			ItemId TEXT,
			ItemType TEXT,
			ItemName TEXT,
			PlaybackMethod TEXT,
			ClientName TEXT,
			DeviceName TEXT,
			PlayDuration INTEGER,
			PauseDuration INTEGER,
			RemoteAddress TEXT,
			TranscodeReasons TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS PlaybackActivity_DateCreated ON PlaybackActivity(DateCreated)`,
		`CREATE INDEX IF NOT EXISTS PlaybackActivity_UserId ON PlaybackActivity(UserId)`,
		`CREATE TABLE IF NOT EXISTS UserList (UserId TEXT PRIMARY KEY)`,
		`CREATE TABLE IF NOT EXISTS Users (
			UserId TEXT PRIMARY KEY,
			UserName TEXT,
			Deleted INTEGER NOT NULL DEFAULT 0,
			UpdatedAt TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS UserAlias (
			ExternalId TEXT PRIMARY KEY,
			UserId TEXT NOT NULL,
			UpdatedAt TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS UserAlias_UserId ON UserAlias(UserId)`,
		`CREATE TABLE IF NOT EXISTS Meta (Key TEXT PRIMARY KEY, Value TEXT)`,
		`CREATE TABLE IF NOT EXISTS ItemSeries (ItemId TEXT PRIMARY KEY, SeriesId TEXT NOT NULL)`,
	}
	for _, stmt := range statements {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("初始化数据库失败: %w", err)
		}
	}
	// 与 Emby 插件相同的容错：旧库缺列时补齐。
	missing, err := s.missingColumns()
	if err != nil {
		return err
	}
	for _, col := range missing {
		if _, err := s.db.Exec("ALTER TABLE PlaybackActivity ADD " + col); err != nil {
			return fmt.Errorf("补充列 %s 失败: %w", col, err)
		}
	}
	return nil
}

func (s *Store) missingColumns() ([]string, error) {
	required := []struct{ name, decl string }{
		{"DateCreated", "DATETIME"}, {"UserId", "TEXT"}, {"ItemId", "TEXT"}, {"ItemType", "TEXT"},
		{"ItemName", "TEXT"}, {"PlaybackMethod", "TEXT"}, {"ClientName", "TEXT"}, {"DeviceName", "TEXT"},
		{"PlayDuration", "INT"}, {"PauseDuration", "INT"}, {"RemoteAddress", "TEXT"}, {"TranscodeReasons", "TEXT"},
	}
	rows, err := s.db.Query(`PRAGMA table_info('PlaybackActivity')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		have[strings.ToLower(name)] = true
	}
	var out []string
	for _, r := range required {
		if !have[strings.ToLower(r.name)] {
			out = append(out, r.name+" "+r.decl)
		}
	}
	return out, rows.Err()
}

// --- 写入 ---

func (s *Store) InsertActivity(a *Activity) (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.Exec(`INSERT INTO PlaybackActivity
		(DateCreated, UserId, ItemId, ItemType, ItemName, PlaybackMethod, ClientName, DeviceName, PlayDuration, PauseDuration, RemoteAddress, TranscodeReasons)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		s.stamp(a.Date), a.UserID, a.ItemID, a.ItemType, a.ItemName, a.PlaybackMethod, a.ClientName, a.DeviceName,
		a.PlayDuration, a.PauseDuration, a.RemoteAddress, a.Transcode)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UpdateProgress(rowID, play, pause int64) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`UPDATE PlaybackActivity SET PlayDuration = ?, PauseDuration = ? WHERE rowid = ?`, play, pause, rowID)
	return err
}

func (s *Store) UpdateItem(rowID int64, itemID, itemType, itemName string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`UPDATE PlaybackActivity SET ItemId = ?, ItemType = ?, ItemName = ? WHERE rowid = ?`,
		itemID, itemType, itemName, rowID)
	return err
}

func (s *Store) DeleteActivity(rowID int64) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.Exec(`DELETE FROM PlaybackActivity WHERE rowid = ?`, rowID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Clear 删除某个用户（空 = 全部）在 before 之前（零值 = 全部）的记录。
func (s *Store) Clear(userID string, before time.Time) (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var conds []string
	var args []any
	if userID != "" {
		conds = append(conds, "UserId = ?")
		args = append(args, userID)
	}
	if !before.IsZero() {
		conds = append(conds, "DateCreated < ?")
		args = append(args, s.stamp(before))
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	res, err := s.db.Exec("DELETE FROM PlaybackActivity"+where, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// Cleanup 按保留天数与最大行数裁剪记录。
func (s *Store) Cleanup(days, maxRows int, now time.Time) (int64, error) {
	var removed int64
	if days > 0 {
		n, err := s.Clear("", now.AddDate(0, 0, -days))
		if err != nil {
			return removed, err
		}
		removed += n
	}
	if maxRows > 0 {
		var count int64
		if err := s.db.QueryRow(`SELECT COUNT(1) FROM PlaybackActivity`).Scan(&count); err != nil {
			return removed, err
		}
		if count > int64(maxRows) {
			s.writeMu.Lock()
			res, err := s.db.Exec(`DELETE FROM PlaybackActivity WHERE rowid IN (
				SELECT rowid FROM PlaybackActivity ORDER BY DateCreated ASC, rowid ASC LIMIT ?)`, count-int64(maxRows))
			s.writeMu.Unlock()
			if err != nil {
				return removed, err
			}
			n, _ := res.RowsAffected()
			removed += n
		}
	}
	return removed, nil
}

// --- 用户目录 ---

func (s *Store) UpsertUser(id, name string, deleted bool) error {
	if id == "" && name == "" {
		return nil
	}
	if id == "" {
		id = "name:" + strings.ToLower(strings.TrimSpace(name))
	}
	if name == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`INSERT INTO Users (UserId, UserName, Deleted, UpdatedAt) VALUES (?,?,?,?)
		ON CONFLICT(UserId) DO UPDATE SET UserName = excluded.UserName, Deleted = excluded.Deleted, UpdatedAt = excluded.UpdatedAt`,
		id, name, boolInt(deleted), s.stamp(time.Now()))
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// HasUser 判断某个 UserId 是否已经在用户目录里。
func (s *Store) HasUser(id string) (bool, error) {
	if strings.TrimSpace(id) == "" {
		return false, nil
	}
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM Users WHERE UserId = ? LIMIT 1`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// FindUserIDByName 按用户名（忽略大小写与首尾空白）找账号主键；重名时视为找不到。
func (s *Store) FindUserIDByName(name string) (string, bool, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return "", false, nil
	}
	rows, err := s.db.Query(`SELECT UserId FROM Users WHERE LOWER(TRIM(COALESCE(UserName,''))) = ? AND COALESCE(Deleted,0) = 0 LIMIT 2`, name)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", false, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	if len(ids) != 1 {
		return "", false, nil
	}
	return ids[0], true, nil
}

// AliasUser 记录外部 ID → 账号主键的映射（宿主对外 ID 与插件事件里的主键不一致时使用）。
func (s *Store) AliasUser(external, userID string) error {
	external = strings.TrimSpace(external)
	userID = strings.TrimSpace(userID)
	if external == "" || userID == "" || external == userID {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`INSERT INTO UserAlias (ExternalId, UserId, UpdatedAt) VALUES (?,?,?)
		ON CONFLICT(ExternalId) DO UPDATE SET UserId = excluded.UserId, UpdatedAt = excluded.UpdatedAt`,
		external, userID, s.stamp(time.Now()))
	return err
}

// LookupAlias 查外部 ID 的映射。
func (s *Store) LookupAlias(external string) (string, bool, error) {
	external = strings.TrimSpace(external)
	if external == "" {
		return "", false, nil
	}
	var uid string
	err := s.db.QueryRow(`SELECT UserId FROM UserAlias WHERE ExternalId = ? LIMIT 1`, external).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return uid, true, nil
}

// Aliases 返回已有的 ID 映射，按外部 ID 排序。
func (s *Store) Aliases() ([]map[string]string, error) {
	rows, err := s.db.Query(`SELECT ExternalId, UserId FROM UserAlias ORDER BY ExternalId`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]string{}
	for rows.Next() {
		var external, uid string
		if err := rows.Scan(&external, &uid); err != nil {
			return nil, err
		}
		out = append(out, map[string]string{"externalId": external, "userId": uid})
	}
	return out, rows.Err()
}

func (s *Store) Users() ([]directoryUser, error) {
	excluded, err := s.Excluded()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT u.UserId, COALESCE(u.UserName,''), COALESCE(u.Deleted,0),
		COALESCE(r.plays,0), COALESCE(r.seconds,0), COALESCE(r.last, '')
		FROM Users u
		LEFT JOIN (
			SELECT UserId, COUNT(1) AS plays, SUM(PlayDuration - PauseDuration) AS seconds, MAX(DateCreated) AS last
			FROM PlaybackActivity GROUP BY UserId
		) r ON r.UserId = u.UserId
		ORDER BY u.UserName COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	out := []directoryUser{}
	for rows.Next() {
		var u directoryUser
		if err := rows.Scan(&u.ID, &u.Name, &u.Deleted, &u.Plays, &u.Seconds, &u.LastAt); err != nil {
			rows.Close()
			return nil, err
		}
		u.Excluded = excluded[u.ID]
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	// 历史记录里出现、但还没有目录项的用户也补上。
	extra, err := s.db.Query(`SELECT a.UserId, COUNT(1), SUM(a.PlayDuration - a.PauseDuration), MAX(a.DateCreated)
		FROM PlaybackActivity a LEFT JOIN Users u ON u.UserId = a.UserId
		WHERE u.UserId IS NULL AND a.UserId IS NOT NULL AND a.UserId <> ''
		GROUP BY a.UserId`)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, u := range out {
		seen[u.ID] = true
	}
	for extra.Next() {
		var u directoryUser
		if err := extra.Scan(&u.ID, &u.Plays, &u.Seconds, &u.LastAt); err != nil {
			return nil, err
		}
		if seen[u.ID] {
			continue
		}
		u.Name = u.ID
		u.Excluded = excluded[u.ID]
		out = append(out, u)
	}
	if err := extra.Err(); err != nil {
		extra.Close()
		return nil, err
	}
	extra.Close()
	return out, nil
}

func (s *Store) Excluded() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT UserId FROM UserList`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// SaveItemSeries 记住剧集条目所属的剧集 ID，海报接口据此取剧集海报。
func (s *Store) SaveItemSeries(itemID, seriesID string) error {
	if itemID == "" || seriesID == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.Exec(`INSERT INTO ItemSeries (ItemId, SeriesId) VALUES (?, ?)
		ON CONFLICT(ItemId) DO UPDATE SET SeriesId = excluded.SeriesId`, itemID, seriesID)
	return err
}

// SeriesMap 批量查询条目 → 剧集 ID。
func (s *Store) SeriesMap(itemIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(itemIDs) == 0 {
		return out, nil
	}
	unique := make([]string, 0, len(itemIDs))
	seen := map[string]bool{}
	for _, id := range itemIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return out, nil
	}
	for start := 0; start < len(unique); start += 500 {
		end := start + 500
		if end > len(unique) {
			end = len(unique)
		}
		chunk := unique[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.db.Query(`SELECT ItemId, SeriesId FROM ItemSeries WHERE ItemId IN (`+placeholders(len(chunk))+`)`, args...)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var item, series string
			if err := rows.Scan(&item, &series); err != nil {
				rows.Close()
				return out, err
			}
			out[item] = series
		}
		rows.Close()
	}
	return out, nil
}

func (s *Store) SetExcluded(userID string, excluded bool) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if excluded {
		_, err := s.db.Exec(`INSERT OR IGNORE INTO UserList (UserId) VALUES (?)`, userID)
		return err
	}
	_, err := s.db.Exec(`DELETE FROM UserList WHERE UserId = ?`, userID)
	return err
}

// --- 读取 ---

func (s *Store) scanActivity(scanner interface{ Scan(...any) error }) (Activity, error) {
	var a Activity
	var date string
	var uid, iid, itype, iname, method, client, device, remote, transcode sql.NullString
	var play, pause sql.NullInt64
	if err := scanner.Scan(&a.RowID, &date, &uid, &iid, &itype, &iname, &method, &client, &device, &play, &pause, &remote, &transcode); err != nil {
		return a, err
	}
	t, err := parseStamp(date, s.zone)
	if err != nil {
		t = time.Time{}
	}
	a.Date = t
	a.UserID, a.ItemID, a.ItemType, a.ItemName = uid.String, iid.String, itype.String, iname.String
	a.PlaybackMethod, a.ClientName, a.DeviceName = method.String, client.String, device.String
	a.RemoteAddress, a.Transcode = remote.String, transcode.String
	a.PlayDuration, a.PauseDuration = play.Int64, pause.Int64
	a.Seconds = a.NetSeconds()
	return a, nil
}

const activityColumns = `a.rowid, a.DateCreated, a.UserId, a.ItemId, a.ItemType, a.ItemName,
	a.PlaybackMethod, a.ClientName, a.DeviceName, a.PlayDuration, a.PauseDuration, a.RemoteAddress, a.TranscodeReasons`

func (s *Store) whereClause(f activityFilter, includeExcluded bool) (string, []any) {
	var conds []string
	var args []any
	if !includeExcluded {
		conds = append(conds, "a.UserId NOT IN (SELECT UserId FROM UserList)")
	}
	if f.UserID != "" {
		conds = append(conds, "a.UserId = ?")
		args = append(args, f.UserID)
	}
	if f.ItemType != "" {
		conds = append(conds, "a.ItemType = ?")
		args = append(args, f.ItemType)
	}
	if f.Search != "" {
		conds = append(conds, "(a.ItemName LIKE ? OR a.ClientName LIKE ? OR a.DeviceName LIKE ? OR a.UserId LIKE ?)")
		like := "%" + f.Search + "%"
		args = append(args, like, like, like, like)
	}
	if !f.From.IsZero() {
		conds = append(conds, "a.DateCreated >= ?")
		args = append(args, s.stamp(f.From))
	}
	if !f.To.IsZero() {
		conds = append(conds, "a.DateCreated <= ?")
		args = append(args, s.stamp(f.To))
	}
	if f.MinSec > 0 {
		conds = append(conds, "(a.PlayDuration - a.PauseDuration) > ?")
		args = append(args, f.MinSec)
	}
	if len(conds) == 0 {
		return "1=1", args
	}
	return strings.Join(conds, " AND "), args
}

func (s *Store) Activities(f activityFilter) ([]Activity, int64, error) {
	where, args := s.whereClause(f, true)
	var total int64
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM PlaybackActivity a WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := "a.DateCreated DESC, a.rowid DESC"
	switch f.Sort {
	case "date_asc":
		order = "a.DateCreated ASC, a.rowid ASC"
	case "duration_desc":
		order = "(a.PlayDuration - a.PauseDuration) DESC, a.DateCreated DESC"
	case "duration_asc":
		order = "(a.PlayDuration - a.PauseDuration) ASC, a.DateCreated DESC"
	}
	size := f.Size
	if size <= 0 {
		size = 25
	}
	page := f.Page
	if page <= 0 {
		page = 1
	}
	offset := (page - 1) * size
	rows, err := s.db.Query(`SELECT `+activityColumns+` FROM PlaybackActivity a WHERE `+where+` ORDER BY `+order+` LIMIT ? OFFSET ?`,
		append(args, size, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		a, err := s.scanActivity(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

// Recent 与 Activities 相同，但不分页（内部聚合用，限制条数）。
func (s *Store) Recent(limit int) ([]Activity, error) {
	rows, err := s.db.Query(`SELECT `+activityColumns+` FROM PlaybackActivity a ORDER BY a.DateCreated DESC, a.rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		a, err := s.scanActivity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) GetActivity(rowID int64) (Activity, bool, error) {
	row := s.db.QueryRow(`SELECT `+activityColumns+` FROM PlaybackActivity a WHERE a.rowid = ?`, rowID)
	a, err := s.scanActivity(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Activity{}, false, nil
	}
	if err != nil {
		return Activity{}, false, err
	}
	return a, true, nil
}

// --- 备份（TSV，与 Emby 插件的 load_backup / save_backup 兼容）---

func cleanTSV(value string) string {
	value = strings.ReplaceAll(value, "\t", " ")
	return strings.ReplaceAll(strings.ReplaceAll(value, "\r", " "), "\n", " ")
}

func (s *Store) ExportTSV() (string, error) {
	rows, err := s.db.Query(`SELECT DateCreated, UserId, ItemId, ItemType, ItemName, PlaybackMethod, ClientName, DeviceName,
		PlayDuration, PauseDuration, RemoteAddress, TranscodeReasons FROM PlaybackActivity ORDER BY DateCreated, rowid`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var date string
		var uid, iid, itype, iname, method, client, device, remote, transcode sql.NullString
		var play, pause sql.NullInt64
		if err := rows.Scan(&date, &uid, &iid, &itype, &iname, &method, &client, &device, &play, &pause, &remote, &transcode); err != nil {
			return "", err
		}
		cells := []string{date, uid.String, iid.String, itype.String, iname.String, method.String, client.String,
			device.String, strconv.FormatInt(play.Int64, 10), strconv.FormatInt(pause.Int64, 10), remote.String, transcode.String}
		for i := range cells {
			cells[i] = cleanTSV(cells[i])
		}
		b.WriteString(strings.Join(cells, "\t"))
		b.WriteString("\n")
	}
	return b.String(), rows.Err()
}

func (s *Store) ImportTSV(data string) (int, error) {
	lines := strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n")
	imported := 0
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO PlaybackActivity
		(DateCreated, UserId, ItemId, ItemType, ItemName, PlaybackMethod, ClientName, DeviceName, PlayDuration, PauseDuration, RemoteAddress, TranscodeReasons)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		tokens := strings.Split(line, "\t")
		if len(tokens) < 10 {
			continue
		}
		for len(tokens) < 12 {
			tokens = append(tokens, "")
		}
		t, err := parseStamp(tokens[0], s.zone)
		if err != nil {
			continue
		}
		play, _ := strconv.ParseInt(strings.TrimSpace(tokens[8]), 10, 64)
		pause, _ := strconv.ParseInt(strings.TrimSpace(tokens[9]), 10, 64)
		var exists int64
		if err := tx.QueryRow(`SELECT COUNT(1) FROM PlaybackActivity WHERE DateCreated = ? AND UserId = ? AND ItemId = ?`,
			s.stamp(t), tokens[1], tokens[2]).Scan(&exists); err != nil {
			return imported, err
		}
		if exists > 0 {
			continue
		}
		if _, err := stmt.Exec(s.stamp(t), tokens[1], tokens[2], tokens[3], tokens[4], tokens[5], tokens[6], tokens[7], play, pause, tokens[10], tokens[11]); err != nil {
			return imported, err
		}
		imported++
	}
	if err := tx.Commit(); err != nil {
		return imported, err
	}
	return imported, nil
}

func (s *Store) SaveBackup(dir string, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	data, err := s.ExportTSV()
	if err != nil {
		return "", err
	}
	name := "playback_reporting_" + now.Format("20060102_150405") + ".tsv"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		return "", err
	}
	// 只保留最近的备份文件
	entries, _ := os.ReadDir(dir)
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".tsv") {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)
	for len(files) > maxBackupFiles {
		_ = os.Remove(filepath.Join(dir, files[0]))
		files = files[1:]
	}
	return name, nil
}

const maxBackupFiles = 20

func (s *Store) LoadBackup(dir, name string) (int, error) {
	if name == "" {
		return 0, errors.New("缺少备份文件名")
	}
	base := filepath.Base(name)
	if base != name || strings.Contains(base, "..") {
		return 0, errors.New("备份文件名不合法")
	}
	path := filepath.Join(dir, base)
	info, err := os.Stat(path)
	if err != nil {
		return 0, errors.New("备份文件不存在")
	}
	if info.Size() > maxBackup {
		return 0, errors.New("备份文件超过 8 MiB")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return s.ImportTSV(string(data))
}

func (s *Store) Backups(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	out := []string{}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".tsv") {
			out = append(out, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out, nil
}

func (s *Store) Counts() (rows, users int64, err error) {
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM PlaybackActivity`).Scan(&rows); err != nil {
		return 0, 0, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(DISTINCT UserId) FROM PlaybackActivity`).Scan(&users); err != nil {
		return 0, 0, err
	}
	return rows, users, nil
}
