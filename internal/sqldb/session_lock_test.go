package sqldb

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// openPostgresSessionLockTest 打开一个池上限受控的隔离 PostgreSQL 连接。
// 池上限是这次事故的关键变量：pgxpool 默认只有 4 条连接，锁内再借连接就会闭环死锁。
func openPostgresSessionLockTest(t *testing.T, maxConns int) *DB {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if raw == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	query := parsed.Query()
	query.Set("pool_max_conns", strconv.Itoa(maxConns))
	parsed.RawQuery = query.Encode()
	db, err := OpenURL(context.Background(), parsed.String())
	if err != nil {
		t.Fatalf("open postgres with pool_max_conns=%d: %v", maxConns, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// advisoryLockState 查询 key 对应的 pg_advisory_lock：当前有几个、由哪个 backend 持有。
// 遗留锁会一直跟在那条会话上，直到连接被销毁，所以这是「有没有还债」的直接证据。
func advisoryLockState(t *testing.T, db *DB, key string) (count int, pid int) {
	t.Helper()
	lockID := hashLockKey(key)
	err := db.QueryRow(context.Background(), `
		SELECT count(*), coalesce(max(pid), 0)
		FROM pg_locks
		WHERE locktype = 'advisory' AND objsubid = 1
		  AND classid = $1::oid AND objid = $2::oid
	`, int64(uint32(lockID>>32)), int64(uint32(lockID))).Scan(&count, &pid)
	if err != nil {
		t.Fatalf("read advisory lock state for %q: %v", key, err)
	}
	return count, pid
}

// waitNoAdvisoryLock 等待锁彻底消失。
// 连接被销毁后 PostgreSQL 需要一点时间回收那个 backend，因此这里给一个有限等待窗口；
// 只要锁真的还挂在使用中的池连接上，就会一直等到超时并失败。
func waitNoAdvisoryLock(t *testing.T, db *DB, key string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if count, _ := advisoryLockState(t, db, key); count == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	count, pid := advisoryLockState(t, db, key)
	t.Fatalf("advisory lock for %q is still held: count=%d pid=%d", key, count, pid)
}

// TestWithSessionLockServesQueriesOnSingleConnectionPool 覆盖事故的最小复现条件：
// 池只有 1 条连接时，锁内的每一次读写都必须复用持锁连接，否则回调会等连接、连接池等锁。
func TestWithSessionLockServesQueriesOnSingleConnectionPool(t *testing.T) {
	db := openPostgresSessionLockTest(t, 1)
	key := "sqldb/test/single-conn-pool"

	done := make(chan error, 1)
	go func() {
		done <- db.WithSessionLock(context.Background(), key, func(ctx context.Context, lock *SessionLock) error {
			for i := 0; i < 3; i++ {
				var value int
				if err := lock.QueryRow(ctx, "SELECT $1::int", i).Scan(&value); err != nil {
					return err
				}
				if value != i {
					return errors.New("lock querier returned unexpected value")
				}
			}
			return nil
		})
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("session lock on single connection pool: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("session lock did not finish within 15s: lock holder is waiting for a pool connection")
	}

	// 锁释放后连接回到池里，普通查询还能正常拿到连接。
	if _, err := db.Exec(context.Background(), "SELECT 1"); err != nil {
		t.Fatalf("query after session lock: %v", err)
	}
}

// TestWithSessionLockKeepsQueriesOnLockedConnection 证明锁内查询和持锁连接是同一条物理连接：
// pg_locks 里这把锁的 backend pid 必须等于锁内会话的 pid。
func TestWithSessionLockKeepsQueriesOnLockedConnection(t *testing.T) {
	db := openPostgresSessionLockTest(t, 4)
	key := "sqldb/test/locked-conn-identity"

	err := db.WithSessionLock(context.Background(), key, func(ctx context.Context, lock *SessionLock) error {
		var sessionPID int
		if err := lock.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&sessionPID); err != nil {
			return err
		}
		count, lockPID := advisoryLockState(t, db, key)
		if count != 1 {
			return fmt.Errorf("expected exactly one advisory lock, got %d", count)
		}
		if sessionPID != lockPID {
			return fmt.Errorf("lock queries ran on pid %d but the lock is held by pid %d", sessionPID, lockPID)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("session lock queries: %v", err)
	}
	waitNoAdvisoryLock(t, db, key)
}

// TestSessionLockCancellationWhileWaitingLeavesNoLock 覆盖「等锁期间取消」：
// 等待者必须立刻返回，且不能留下残留锁。
func TestSessionLockCancellationWhileWaitingLeavesNoLock(t *testing.T) {
	db := openPostgresSessionLockTest(t, 2)
	key := "sqldb/test/cancel-while-waiting"

	holderEntered := make(chan struct{})
	releaseHolder := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- db.WithSessionLock(context.Background(), key, func(context.Context, *SessionLock) error {
			close(holderEntered)
			<-releaseHolder
			return nil
		})
	}()
	<-holderEntered
	if count, _ := advisoryLockState(t, db, key); count != 1 {
		t.Fatalf("holder should own exactly 1 lock, got %d", count)
	}

	waitCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := db.WithSessionLock(waitCtx, key, func(context.Context, *SessionLock) error { return nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiter error = %v, want deadline exceeded", err)
	}
	close(releaseHolder)
	if err := <-holderDone; err != nil {
		t.Fatalf("holder session lock: %v", err)
	}
	waitNoAdvisoryLock(t, db, key)
}

// TestSessionLockCancellationDuringGrantLeavesNoLock 覆盖最危险的边界：
// 取消与「锁刚授予」几乎同时发生，pg_advisory_lock 返回错误但会话其实已经持锁。
// 这种状态必须靠有限时清理或销毁连接收尾，每一轮都不能留下残留锁。
func TestSessionLockCancellationDuringGrantLeavesNoLock(t *testing.T) {
	db := openPostgresSessionLockTest(t, 4)
	key := "sqldb/test/cancel-during-grant"

	for round := 0; round < 5; round++ {
		holderEntered := make(chan struct{})
		releaseHolder := make(chan struct{})
		holderDone := make(chan error, 1)
		go func() {
			holderDone <- db.WithSessionLock(context.Background(), key, func(context.Context, *SessionLock) error {
				close(holderEntered)
				<-releaseHolder
				return nil
			})
		}()
		<-holderEntered

		waitCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		waiterDone := make(chan error, 1)
		go func() {
			waiterDone <- db.WithSessionLock(waitCtx, key, func(context.Context, *SessionLock) error { return nil })
		}()

		// 让等待者的超时和持锁者的释放撞在一起，逼迫「取消时锁刚好授予」的竞态出现。
		time.Sleep(200 * time.Millisecond)
		close(releaseHolder)
		if err := <-holderDone; err != nil {
			cancel()
			t.Fatalf("round %d holder session lock: %v", round, err)
		}
		<-waiterDone
		cancel()

		// 连接被销毁后 PostgreSQL 回收 backend 需要一点时间，这里是有限等待而非立即断言。
		waitNoAdvisoryLock(t, db, key)
	}
}

// TestDestroyPostgresSessionConnDiscardsLockedSession 覆盖解锁路径不可用时的保底处理：
// 直接销毁持锁连接，锁必须随 backend 一起消失，不能跟着连接回到池里。
func TestDestroyPostgresSessionConnDiscardsLockedSession(t *testing.T) {
	db := openPostgresSessionLockTest(t, 1)
	// 断言观察走另一条连接，避免「池上限 1 + 自己占着唯一连接」把测试本身卡住。
	admin := openPostgresSessionLockTest(t, 1)
	key := "sqldb/test/destroy-locked-conn"
	ctx := context.Background()

	conn, err := db.pgDB.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", hashLockKey(key)); err != nil {
		t.Fatalf("take advisory lock: %v", err)
	}
	if count, _ := advisoryLockState(t, admin, key); count != 1 {
		t.Fatalf("lock should be held once, got %d", count)
	}

	destroyPostgresSessionConn(conn)
	waitNoAdvisoryLock(t, admin, key)

	// 槽位必须归还原池，且再借到的连接是健康连接：销毁连接不能把自己的池配额一起卡死。
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer probeCancel()
	probe, err := db.pgDB.Conn(probeCtx)
	if err == nil {
		err = probe.QueryRowContext(probeCtx, "SELECT 1").Scan(new(int))
		_ = probe.Close()
	}
	if err != nil {
		t.Fatalf("pool unusable after destroying locked connection: %v", err)
	}
}

// TestSessionLockCleanupDestroysConnectionWhenUnlockFails 覆盖端到端的「持锁后异常 + 解锁失败」：
// 连接在解锁前被强制断开，清理无法确认锁归属，必须收尾到没有任何残留锁。
func TestSessionLockCleanupDestroysConnectionWhenUnlockFails(t *testing.T) {
	db := openPostgresSessionLockTest(t, 1)
	admin := openPostgresSessionLockTest(t, 1)
	key := "sqldb/test/unlock-failure"
	lockID := hashLockKey(key)
	ctx := context.Background()

	conn, err := db.pgDB.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", lockID); err != nil {
		t.Fatalf("take advisory lock: %v", err)
	}
	var pid int
	if err := conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatalf("read backend pid: %v", err)
	}
	if count, _ := advisoryLockState(t, admin, key); count != 1 {
		t.Fatalf("lock should be held once, got %d", count)
	}

	// 模拟解锁前连接被强制断开（线上 pg_terminate_backend 之后就是这种状态）。
	if _, err := admin.Exec(ctx, "SELECT pg_terminate_backend($1)", pid); err != nil {
		t.Fatalf("terminate lock backend: %v", err)
	}
	if err := db.releasePostgresSessionLock(conn, lockID); err == nil {
		t.Fatal("release on a dead connection unexpectedly succeeded")
	}
	waitNoAdvisoryLock(t, admin, key)

	// 池仍然可用，且下一次会话锁能正常拿到（有限时，避免把测试挂死）。
	lockCtx, lockCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer lockCancel()
	if err := db.WithSessionLock(lockCtx, key, func(context.Context, *SessionLock) error { return nil }); err != nil {
		t.Fatalf("session lock after failed release: %v", err)
	}
}

// TestTrySessionLockReleasesLock 确认后台任务用的非阻塞锁同样不残留。
func TestTrySessionLockReleasesLock(t *testing.T) {
	db := openPostgresSessionLockTest(t, 2)
	key := "sqldb/test/try-lock"

	unlock, locked, err := db.TrySessionLock(context.Background(), key)
	if err != nil || !locked {
		t.Fatalf("try session lock: locked=%v err=%v", locked, err)
	}
	if count, _ := advisoryLockState(t, db, key); count != 1 {
		t.Fatalf("try lock should hold exactly 1 lock, got %d", count)
	}
	unlock()
	waitNoAdvisoryLock(t, db, key)
	// 重复解锁必须幂等，不能把连接二次归还成脏状态。
	unlock()
	if unlockAgain, lockedAgain, err := db.TrySessionLock(context.Background(), key); err != nil || !lockedAgain {
		t.Fatalf("re-try session lock: locked=%v err=%v", lockedAgain, err)
	} else {
		unlockAgain()
	}
}

// TestWithSessionLockWaitIsCancellableOnSQLite 覆盖 SQLite 进程内互斥的取消语义。
func TestWithSessionLockWaitIsCancellableOnSQLite(t *testing.T) {
	db, err := OpenURL(context.Background(), "sqlite://"+t.TempDir()+"/lock.db")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = db.Close() }()

	key := "sqldb/test/sqlite-cancel"
	holderEntered := make(chan struct{})
	releaseHolder := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- db.WithSessionLock(context.Background(), key, func(context.Context, *SessionLock) error {
			close(holderEntered)
			<-releaseHolder
			return nil
		})
	}()
	<-holderEntered

	waitCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err = db.WithSessionLock(waitCtx, key, func(context.Context, *SessionLock) error { return nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("sqlite waiter error = %v, want deadline exceeded", err)
	}
	close(releaseHolder)
	if err := <-holderDone; err != nil {
		t.Fatalf("sqlite holder session lock: %v", err)
	}

	// 等待者退出后锁必须可再次获取，不能把进程内互斥锁卡死。
	if err := db.WithSessionLock(context.Background(), key, func(context.Context, *SessionLock) error { return nil }); err != nil {
		t.Fatalf("sqlite session lock after cancelled waiter: %v", err)
	}
}
