package main

// 运维子命令(本地闭环,不经过网络)。
//
// 为什么要有这些命令:admin_key 在 v0.3.1 被移除后,"owner 忘了密码"需要一个
// **不依赖 Web 登录**的救援入口。云主机的运维权限本身已经是最强的信任边界
// (能改二进制、能读库),再维护一份长期有效的万能口令,只会多一个泄露面:
//   - 会被写进脚本、贴在聊天里、留进截图
//   - 改密踢旧(token_version)踢不掉它,鉴权口径分裂
//   - 前端已经没有输入它的地方,留着就是个只能靠 curl 用的暗门
//
// 所以救援改成"能登机器才能做"的一次性本地操作:直接改库,顺带 bump
// token_version 把旧会话全部踢掉。用完即走,没有需要保管的长期凭证。
//
// 用法:
//	tts-api reset-password --user admin            # 生成随机密码并打印一次
//	tts-api reset-password --user admin --password 'xxx'
//	tts-api list-users
//
// 数据库路径默认取 TTS_DB_PATH,否则 ./tts.db;容器里通常是 /data/tts.db。

import (
	"crypto/rand"
	"flag"
	"fmt"
	"math/big"
	"os"
	"text/tabwriter"

	"github.com/volcano-tts/tts-api/controller"
	"github.com/volcano-tts/tts-api/store"
)

// runCLI 处理运维子命令;返回 true 表示本次进程只做这一件事,不需要起服务。
func runCLI(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "reset-password":
		if err := cliResetPassword(args[1:]); err != nil {
			fmt.Fprintf(os.Stderr, "reset-password 失败: %v\n", err)
			os.Exit(1)
		}
		return true
	case "list-users":
		if err := cliListUsers(args[1:]); err != nil {
			fmt.Fprintf(os.Stderr, "list-users 失败: %v\n", err)
			os.Exit(1)
		}
		return true
	case "help", "-h", "--help":
		cliUsage()
		return true
	}
	return false
}

func cliUsage() {
	fmt.Print(`TTSHub 服务端

  tts-api                    启动 HTTP 服务
  tts-api reset-password     重置账号密码(本机执行,会踢掉该账号所有旧会话)
      --user <name>          账号名(默认 admin)
      --password <pwd>       指定新密码;省略则生成 16 位随机密码并打印一次
      --db <path>            数据库路径(默认 $TTS_DB_PATH 或 ./tts.db)
  tts-api list-users         列出账号(id / 名称 / 角色 / 状态 / 是否已设密码 / 令牌版本)
      --db <path>
  tts-api help               显示本帮助

找回密码示例(Docker):
  docker exec -it <容器名> ./tts-api reset-password --user admin --db /data/tts.db
`)
}

// openStore 打开数据库;错误信息里带上路径,避免"在错的目录跑命令"这种误判。
func openStore(path string) (*store.Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("数据库不存在: %s(用 --db 指定,或用 TTS_DB_PATH 环境变量)", path)
	}
	st, err := store.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开 %s 失败: %w", path, err)
	}
	return st, nil
}

func cliResetPassword(args []string) error {
	fs := flag.NewFlagSet("reset-password", flag.ExitOnError)
	dbPath := fs.String("db", ttsDBPath(), "数据库路径")
	name := fs.String("user", "admin", "账号名")
	pwd := fs.String("password", "", "新密码;省略则自动生成")
	if err := fs.Parse(args); err != nil {
		return err
	}

	st, err := openStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	u, err := st.UserGetByName(*name)
	if err != nil {
		return fmt.Errorf("账号 %q 不存在(可用 list-users 查看): %w", *name, err)
	}
	if u.Status == store.UserDeleteStatus {
		return fmt.Errorf("账号 %q 已被软删除,不能重置", *name)
	}

	plain := *pwd
	generated := false
	if plain == "" {
		plain, err = randomPassword(16)
		if err != nil {
			return err
		}
		generated = true
	}
	if err := controller.ValidatePassword(plain); err != nil {
		return fmt.Errorf("密码不合规: %w", err)
	}
	hash, err := controller.HashPassword(plain)
	if err != nil {
		return err
	}

	ver, err := st.UserSetPassword(u.ID, hash)
	if err != nil {
		return fmt.Errorf("写密码失败(服务在跑时可能持有写锁,可先停服务): %w", err)
	}

	fmt.Printf("已重置账号 %q(role=%s)的密码。\n", u.Name, u.Role)
	if generated {
		fmt.Printf("新密码(仅显示这一次): %s\n", plain)
	}
	fmt.Printf("token_version -> %d:该账号此前签发的 JWT 全部失效,需要重新登录。\n", ver)
	return nil
}

func cliListUsers(args []string) error {
	fs := flag.NewFlagSet("list-users", flag.ExitOnError)
	dbPath := fs.String("db", ttsDBPath(), "数据库路径")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := openStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	users, err := st.UserListAll()
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\t名称\t角色\t状态\t已设密码\t令牌版本")
	for _, u := range users {
		fmt.Fprintf(w, "%d\t%s\t%s\t%d\t%v\t%d\n", u.ID, u.Name, u.Role, u.Status, u.PasswordHash != "", u.TokenVersion)
	}
	return w.Flush()
}

// randomPassword 生成 n 位随机密码。字符集刻意去掉了 0/O/1/l/I 这类易混字符,
// 因为这条密码常常要被人工从终端抄到登录页。
func randomPassword(n int) (string, error) {
	const charset = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, n)
	max := big.NewInt(int64(len(charset)))
	for i := range b {
		idx, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("生成随机密码失败: %w", err)
		}
		b[i] = charset[idx.Int64()]
	}
	return string(b), nil
}
