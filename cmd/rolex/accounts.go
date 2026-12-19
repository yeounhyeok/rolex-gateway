package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/backend/claude"
	"time"
)

func accounts(args []string) int {
	home, e := os.UserHomeDir()
	if e != nil {
		return 1
	}
	root := filepath.Join(home, ".rolex")
	bin := filepath.Join(home, ".local/bin/claude")
	if len(args) == 2 && (args[0] == "relogin" || args[0] == "status") {
		if _, err := os.Lstat(filepath.Join(root, "account-identities")); err != nil {
			fmt.Fprintln(os.Stderr, "등록된 ROLEX 계정이 없습니다.")
			return 1
		}
		p, err := claude.EnrolledPair(context.Background(), root, bin)
		if err != nil {
			return 1
		}
		if args[0] == "status" {
			exp, err := p.LoginStatus(context.Background(), args[1])
			if err != nil {
				fmt.Println("계정 확인 필요")
				return 1
			}
			if !exp.After(time.Now()) {
				fmt.Println("인증 만료 · 자동 갱신 대기")
				return 1
			}
			fmt.Println("등록 계정 일치 · 현재 인증 만료", exp.Local().Format("01-02 15:04 MST"))
			return 0
		}
		if err = p.Relogin(args[1]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println("등록 계정 확인 및 로그인 갱신 완료")
		return 0
	}
	if len(args) == 2 && args[0] == "login" {
		if _, err := os.Lstat(filepath.Join(root, "account-identities")); !os.IsNotExist(err) {
			return accounts([]string{"relogin", args[1]})
		}
		if claude.Login(root, bin, args[1]) != nil {
			return 1
		}
		return 0
	}
	if len(args) != 1 || args[0] != "check" {
		return 2
	}
	_, ok, e := claude.PairStatus(context.Background(), root, bin)
	json.NewEncoder(os.Stdout).Encode(map[string]bool{claude.First: ok[0], claude.Second: ok[1], "distinct_ready": e == nil})
	if e != nil {
		return 1
	}
	return 0
}
