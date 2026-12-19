package claude

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// Login to an enrolled slot never changes the identity pin, the transcript
// directory, or the gateway process. All interactive I/O stays on the TTY.
func (p Pair) Relogin(name string) error {
	for _, f := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
		if info, e := f.Stat(); e != nil || info.Mode()&os.ModeCharDevice == 0 {
			return ErrAccount
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	for i, id := range p.IDs {
		if id.Name == name && p.Valid() {
			return p.profiles[i].relogin(ctx, id)
		}
	}
	return ErrAccount
}

func (c Config) matches(ctx context.Context, id Identity) bool {
	st, err := c.probe(ctx)
	if err != nil {
		return false
	}
	fp, err := st.identity(c.Home)
	return err == nil && fp == id.Fingerprint
}

// Local status only. Never emit identifiers, token material or raw CLI errors.
func (p Pair) LoginStatus(ctx context.Context, name string) (time.Time, error) {
	for i, id := range p.IDs {
		if name == id.Name && p.Valid() {
			c := p.profiles[i]
			if !c.matches(ctx, id) {
				return time.Time{}, ErrAccount
			}
			a, err := c.access()
			if err != nil {
				return time.Time{}, err
			}
			return time.UnixMilli(a.ExpiresAt), nil
		}
	}
	return time.Time{}, ErrAccount
}

func (c Config) relogin(ctx context.Context, id Identity) error {
	dir, err := os.MkdirTemp(c.Home, ".sign-in-")
	if err != nil {
		return ErrAccount
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(dir)
		}
	}()
	stage := Config{Home: dir, Dir: filepath.Join(dir, "work"), Binary: c.Binary}
	for _, d := range []string{stage.Dir, filepath.Join(dir, ".claude")} {
		if os.Mkdir(d, 0700) != nil {
			return ErrAccount
		}
	}
	cmd := exec.CommandContext(ctx, c.Binary, "auth", "login", "--claudeai")
	cmd.Dir, cmd.Env = stage.Dir, stage.env()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if cmd.Run() != nil {
		return errors.New("로그인이 취소됐거나 실패했습니다. 기존 인증을 유지합니다.")
	}
	if !stage.matches(ctx, id) {
		return errors.New("등록된 이메일과 조직을 확인하지 못했습니다. 올바른 계정으로 다시 시도하세요. 기존 인증을 유지합니다.")
	}
	a, err := stage.access()
	if err != nil || time.Until(time.UnixMilli(a.ExpiresAt)) < time.Minute {
		return errors.New("새 인증의 유효기간을 확인할 수 없습니다. 기존 인증을 유지합니다.")
	}
	// A warm worker can own a shared lease for up to ten minutes. Wait
	// for natural release, never evict it or stop unrelated accounts.
	lease, err := c.lease(syscall.LOCK_EX)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		fmt.Fprintln(os.Stderr, "이 계정의 작업이 끝나기를 기다립니다. Ctrl+C로 취소할 수 있습니다.")
		for errors.Is(err, syscall.EWOULDBLOCK) {
			select {
			case <-ctx.Done():
				return ErrAccount
			case <-time.After(time.Second):
				lease, err = c.lease(syscall.LOCK_EX)
			}
		}
	}
	if err != nil {
		return ErrAccount
	}
	defer lease.Close()
	path := c.credentialPath()
	backup := filepath.Join(dir, "previous")
	_, err = os.Lstat(path)
	hadOld := !os.IsNotExist(err)
	if hadOld {
		old, e := privateValue(path)
		if e != nil || os.WriteFile(backup, old, 0600) != nil {
			return ErrAccount
		}
	}
	if ctx.Err() != nil || os.Rename(stage.credentialPath(), path) != nil {
		return ErrAccount
	}
	if !c.matches(ctx, id) {
		if hadOld {
			err = os.Rename(backup, path)
		} else {
			err = os.Remove(path)
		}
		if err != nil {
			cleanup = false
			return fmt.Errorf("인증 복원 실패. 보호된 임시 폴더를 확인하세요. %s", dir)
		}
		return errors.New("적용 후 계정 검증에 실패해 기존 상태로 복원했습니다.")
	}
	return nil
}
