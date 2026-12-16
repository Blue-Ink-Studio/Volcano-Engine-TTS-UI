// controller/users.go — 阶段 3b 用户管理接口(读 + 写)
//
// API 契约严格按策划文档 §4.1;字段名/层级/错误码都以契约为准
// (前端将严格依赖该契约实现,故响应只输出契约列出的字段)。
//
// 统一约定:
//   - 分页 limit 默认 20、上限 100;offset >= 0
//   - 错误体 {"error":{message,type,code}}(middleware.SendJSONError)
//   - 404 code=not_found;409 code=duplicate_name
package controller

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/volcano-tts/tts-api/middleware"
	"github.com/volcano-tts/tts-api/store"
)

// 分页统一口径(策划 §4 开头)。
const (
	defaultPageLimit = 20
	maxPageLimit     = 100
)

// parsePagination 解析 limit/offset,套用统一默认值与上限。
func parsePagination(r *http.Request) (limit, offset int) {
	limit = parseIntQuery(r, "limit", defaultPageLimit)
	offset = parseIntQuery(r, "offset", 0)
	if limit <= 0 {
		limit = defaultPageLimit
	}
	if limit > maxPageLimit {
		limit = maxPageLimit
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// ---- 响应视图(只含契约字段) -----------------------------------------

// userListItem 对应契约 GET /users 的 items 元素。
// STAGE4 追加 balance / is_admin;STAGE5 追加 role / user_group（is_admin 改为派生）。
type userListItem struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Status        int    `json:"status"`
	UsedQuota     int64  `json:"used_quota"`
	TokenCount    int    `json:"token_count"`
	Balance       int64  `json:"balance"`
	Role          string `json:"role"`
	UserGroup     string `json:"user_group"`
	IsAdmin       bool   `json:"is_admin"` // 派生自 Role
	ForcePWChange bool   `json:"force_pw_change"`
	CreatedAt     string `json:"created_at"`
}

// userDetail 对应契约 GET /users/{id} 与 PATCH 的响应。
// STAGE4 追加 balance / is_admin;STAGE5 追加 role / user_group（is_admin 改为派生）。
type userDetail struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Status    int    `json:"status"`
	UsedQuota int64  `json:"used_quota"`
	Balance   int64  `json:"balance"`
	Role      string `json:"role"`
	UserGroup string `json:"user_group"`
	IsAdmin   bool   `json:"is_admin"` // 派生自 Role
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func newUserDetail(u *store.User) userDetail {
	return userDetail{
		ID:        u.ID,
		Name:      u.Name,
		Status:    u.Status,
		UsedQuota: u.UsedQuota,
		Balance:   u.Balance,
		Role:      u.Role,
		UserGroup: u.UserGroup,
		IsAdmin:   u.IsAdmin,
		CreatedAt: u.CreatedAt,
		UpdatedAt: u.UpdatedAt,
	}
}

// ---- GET /api/admin/users -------------------------------------------

// UsersListHandler GET /api/admin/users?limit&offset&search
// 返回 {items:[...], total, limit, offset};search 匹配 name(模糊)。
func UsersListHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s := requireStoreDB(w)
	if s == nil {
		return
	}
	limit, offset := parsePagination(r)
	search := strings.TrimSpace(r.URL.Query().Get("search"))

	rows, total, err := s.UserSearch(search, limit, offset)
	if err != nil {
		log.Printf("[users] search: %v", err)
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"list users failed", "server_error", "db_read_failed")
		return
	}
	items := make([]userListItem, 0, len(rows))
	for _, it := range rows {
		items = append(items, userListItem{
			ID:            it.ID,
			Name:          it.Name,
			Status:        it.Status,
			UsedQuota:     it.UsedQuota,
			TokenCount:    it.TokenCount,
			Balance:       it.Balance,
			Role:          it.Role,
			UserGroup:     it.UserGroup,
			IsAdmin:       it.IsAdmin,
			ForcePWChange: it.ForcePWChange,
			CreatedAt:     it.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

// ---- POST /api/admin/users ------------------------------------------

// userCreateReq 是建号入参。
// STAGE4(D26)扩展 balance / is_admin / password:
//   - password 不传 → password_hash 留空,该账号走"首次设密"流程(D8/D23)
//   - balance > 0 → 走 UserCreateWithBalance 记 charge_logs(type=grant, D33)
type userCreateReq struct {
	Name    string `json:"name"`
	Status  *int   `json:"status"`
	Balance *int   `json:"balance"`
	// STAGE5:role / user_group 为首选字段;is_admin 保留为兼容别名(契约 §6.2)。
	// `role:"owner"` 在此**被拒绝** —— owner 只能由 setup 创建或经 TransferOwner 转让。
	Role      *string `json:"role"`
	UserGroup *string `json:"user_group"`
	IsAdmin   *bool   `json:"is_admin"`
	Password  *string `json:"password"`
}

// UsersCreateHandler POST /api/admin/users
// → 201 {id,name,status,created_at,balance,is_admin}(§8.3:现有形状 + balance)
func UsersCreateHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s := requireStoreDB(w)
	if s == nil {
		return
	}
	var req userCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		middleware.SendJSONError(w, http.StatusBadRequest,
			"invalid JSON body", "invalid_request_error", "bad_request")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		middleware.SendJSONError(w, http.StatusBadRequest,
			"name is required", "invalid_request_error", "missing_name")
		return
	}
	status := 1
	if req.Status != nil {
		status = *req.Status
	}
	if status != 1 && status != 2 {
		middleware.SendJSONError(w, http.StatusBadRequest,
			"status must be 1 (enabled) or 2 (disabled)", "invalid_request_error", "bad_status")
		return
	}

	// 口令可选:传了就必须合规(D19);不传则留空,走首次设密(D8)
	var hash string
	if req.Password != nil {
		if err := ValidatePassword(*req.Password); err != nil {
			middleware.SendJSONError(w, http.StatusBadRequest,
				err.Error(), "invalid_request_error", "weak_password")
			return
		}
		h, err := HashPassword(*req.Password)
		if err != nil {
			log.Printf("[users] create hash password: %v", err)
			middleware.SendJSONError(w, http.StatusInternalServerError,
				"hash password failed", "server_error", "internal_error")
			return
		}
		hash = h
	}

	// STAGE5:role 优先,is_admin 为兼容别名(is_admin=true → 'admin',**永不是 owner**)。
	role := store.RoleUser
	if req.IsAdmin != nil && *req.IsAdmin {
		role = store.RoleAdmin
	}
	if req.Role != nil {
		role = strings.TrimSpace(*req.Role)
	}
	if !store.ValidRole(role) {
		middleware.SendJSONError(w, http.StatusBadRequest,
			"role must be owner/admin/user", "invalid_request_error", "invalid_role")
		return
	}
	// owner 的唯一性由 DB 索引兜底,但建号接口直接拒绝更清楚:想换超管请用 PATCH {role:"owner"} 转让。
	if role == store.RoleOwner {
		middleware.SendJSONError(w, http.StatusBadRequest,
			`owner can only be created by setup or transferred via PATCH {"role":"owner"}`,
			"invalid_request_error", "invalid_role")
		return
	}
	// user_group:省略 → default;给了就当白名单子集校验(非空)
	userGroup := "default"
	if req.UserGroup != nil {
		userGroup = store.NormalizeUserGroup(*req.UserGroup)
	}
	if !store.ValidUserGroup(userGroup) {
		middleware.SendJSONError(w, http.StatusBadRequest,
			"user_group must be a non-empty subset of default/vip/svip",
			"invalid_request_error", "invalid_group")
		return
	}
	// 负数余额无意义:按 0 处理(不写 charge_logs)
	balance := int64(0)
	if req.Balance != nil && *req.Balance > 0 {
		balance = int64(*req.Balance)
	}

	// 建号时带了密码 = 密码由管理员代设(用户不知道管理员是否留了副本),
	// 一律打上 force_pw_change:首次登录只能改密,改完才具备任何能力。
	newUser := store.User{
		Name: req.Name, Status: status, PasswordHash: hash,
		Role: role, UserGroup: userGroup,
		ForcePWChange: hash != "",
	}
	var id int64
	var err error
	if balance > 0 {
		// D33:admin 建号填的初始额度也要记账
		id, err = s.UserCreateWithBalance(newUser, balance, store.ChargeSourceAdminCreate, "建号初始额度")
	} else {
		id, err = s.UserInsert(newUser)
	}
	if err != nil {
		switch {
		case errors.Is(err, store.ErrDuplicate):
			middleware.SendJSONError(w, http.StatusConflict,
				"user name already exists", "invalid_request_error", "duplicate_name")
		case errors.Is(err, store.ErrInvalid):
			middleware.SendJSONError(w, http.StatusBadRequest,
				err.Error(), "invalid_request_error", "bad_request")
		default:
			log.Printf("[users] insert: %v", err)
			middleware.SendJSONError(w, http.StatusInternalServerError,
				"insert failed", "server_error", "db_write_failed")
		}
		return
	}
	u, err := s.UserGet(id)
	if err != nil {
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"read back failed", "server_error", "db_read_failed")
		return
	}
	log.Printf("[users] 建号成功 id=%d name=%q role=%s user_group=%s balance=%d",
		u.ID, u.Name, u.Role, u.UserGroup, u.Balance)
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         u.ID,
		"name":       u.Name,
		"status":     u.Status,
		"created_at": u.CreatedAt,
		"balance":    u.Balance,
		"role":       u.Role,
		"user_group": u.UserGroup,
		"is_admin":   u.IsAdmin, // 派生自 role
		// 前端据此提示"该账号首次登录必须改密"
		"force_pw_change": u.ForcePWChange,
	})
}

// ---- GET /api/admin/users/{id} --------------------------------------

// UsersGetHandler GET /api/admin/users/{id} → 200 userDetail / 404
func UsersGetHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s := requireStoreDB(w)
	if s == nil {
		return
	}
	id := parseIDFromPath(w, r)
	if id == 0 {
		return
	}
	u, err := s.UserGet(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			sendNotFound(w, "user not found")
			return
		}
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"get user failed", "server_error", "db_read_failed")
		return
	}
	writeJSON(w, http.StatusOK, newUserDetail(u))
}

// ---- PATCH /api/admin/users/{id} -----------------------------------

type userUpdateReq struct {
	Name   *string `json:"name"`
	Status *int    `json:"status"`
	// STAGE5:role / user_group 为首选;is_admin 为兼容别名(**role 优先**,契约 §6.2)
	Role      *string `json:"role"`
	UserGroup *string `json:"user_group"`
	IsAdmin   *bool   `json:"is_admin"`
}

// guardLastOwner 实施「唯一 owner 保护」(STAGE5 §5,取代 STAGE4 的 last_admin)。
//
// 判定口径:目标 `role='owner'` 且当前未被软删的 owner 总数 <= 1 时,拒绝把它
// 降级 / 禁用 / 删除 —— 否则系统将不再有超管。
//
// 两处刻意与 STAGE4 不同:
//   - **admin 不再受保护**(定案 C2):admin 被全部降级无害,owner 随时能再提人;
//   - **不给管理凭证开后门**:owner 忘密码的自救路径是本机 reset-password,转让走 TransferOwner,
//     那条路永远留下**恰好一个** owner;而"降成零 owner"不是自救,是自锁。
//
// 返回 true 表示已写出 409 last_owner(调用方直接 return)。
func guardLastOwner(w http.ResponseWriter, s *store.Store, u *store.User, degrade, disable bool) bool {
	if u == nil || (!degrade && !disable) {
		return false
	}
	if u.Role != store.RoleOwner {
		return false // 只有 owner 需要保护
	}
	n, err := s.CountActiveOwners()
	if err != nil {
		log.Printf("[users] count active owners: %v", err)
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"count owners failed", "server_error", "db_read_failed")
		return true
	}
	if n > 1 {
		return false
	}
	log.Printf("[users] 拒绝操作:user_id=%d 是唯一 owner(STAGE5 §5)", u.ID)
	middleware.SendJSONError(w, http.StatusConflict,
		"the system must keep at least one owner", "invalid_request_error", "last_owner")
	return true
}

// UsersUpdateHandler PATCH /api/admin/users/{id}
// 指针语义:nil=不改;改名重名 → 409 duplicate_name;软删用户 → 404;
// 动到唯一管理员(D26)→ 409 last_admin。
func UsersUpdateHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s := requireStoreDB(w)
	if s == nil {
		return
	}
	id := parseIDFromPath(w, r)
	if id == 0 {
		return
	}
	var req userUpdateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		middleware.SendJSONError(w, http.StatusBadRequest,
			"invalid JSON body", "invalid_request_error", "bad_request")
		return
	}

	// 先取当前行:既做 404 判定,也作为 D26 保护的判据
	cur, err := s.UserGet(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			sendNotFound(w, "user not found")
			return
		}
		log.Printf("[users] update preload id=%d: %v", id, err)
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"get user failed", "server_error", "db_read_failed")
		return
	}
	if cur.Status == store.UserDeleteStatus {
		sendNotFound(w, "user not found")
		return
	}
	// STAGE5:解析期望 role —— `role` 字段优先,`is_admin` 为兼容别名。
	// desiredRole == "" 表示"本次不改 role"。
	desiredRole := ""
	if req.IsAdmin != nil {
		if *req.IsAdmin {
			desiredRole = store.RoleAdmin
		} else {
			desiredRole = store.RoleUser
		}
	}
	if req.Role != nil {
		desiredRole = strings.TrimSpace(*req.Role)
		if !store.ValidRole(desiredRole) {
			middleware.SendJSONError(w, http.StatusBadRequest,
				"role must be owner/admin/user", "invalid_request_error", "invalid_role")
			return
		}
	}

	// 转让 owner:显式 `role:"owner"` ⇒ 原子 TransferOwner。
	//
	// 定案 A2:本端点整体**只挂 RequireAdminOrJWT**,owner 权限在这里**按字段条件判定** ——
	// 若给整个端点挂 RequireOwner,admin 连改 user_group 都会被 403,违反权限矩阵。
	if desiredRole == store.RoleOwner && cur.Role != store.RoleOwner {
		if !middleware.RequireOwnerForRequest(r) {
			middleware.SendJSONError(w, http.StatusForbidden,
				"owner privilege required", "authentication_error", "owner_required")
			return
		}
		oldID, err := s.CurrentOwnerID()
		if err != nil {
			log.Printf("[users] current owner id: %v", err)
			middleware.SendJSONError(w, http.StatusInternalServerError,
				"read owner failed", "server_error", "db_read_failed")
			return
		}
		if err := s.TransferOwner(oldID, id); err != nil {
			switch {
			case errors.Is(err, store.ErrNotFound):
				sendNotFound(w, "user not found")
			case errors.Is(err, store.ErrInvalid):
				middleware.SendJSONError(w, http.StatusBadRequest,
					"target user is not eligible for ownership (must be enabled)",
					"invalid_request_error", "invalid_target")
			default:
				log.Printf("[users] transfer owner old=%d new=%d: %v", oldID, id, err)
				middleware.SendJSONError(w, http.StatusInternalServerError,
					"transfer owner failed", "server_error", "db_write_failed")
			}
			return
		}
		log.Printf("[users] owner 转让:old=%d new=%d", oldID, id)
		desiredRole = "" // 已由 TransferOwner 写入,避免通用 patch 二次写
	}

	// user_group 预校验,给出精确的 invalid_group(store 层只会报 ErrInvalid)
	if req.UserGroup != nil {
		norm := store.NormalizeUserGroup(*req.UserGroup)
		if !store.ValidUserGroup(norm) {
			middleware.SendJSONError(w, http.StatusBadRequest,
				"user_group must be a non-empty subset of default/vip/svip",
				"invalid_request_error", "invalid_group")
			return
		}
		req.UserGroup = &norm
	}

	degrade := desiredRole != "" && desiredRole != store.RoleOwner
	disable := req.Status != nil && *req.Status == 2 // 2 = disabled(3=deleted 走 DELETE)
	if guardLastOwner(w, s, cur, degrade, disable) {
		return
	}

	var rolePtr *string
	if desiredRole != "" {
		rolePtr = &desiredRole
	}
	patch := store.UserUpdatePatch{
		Name: req.Name, Status: req.Status, Role: rolePtr, UserGroup: req.UserGroup,
	}
	if err := s.UserUpdate(id, patch); err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			sendNotFound(w, "user not found")
		case errors.Is(err, store.ErrDuplicate):
			middleware.SendJSONError(w, http.StatusConflict,
				"user name already exists", "invalid_request_error", "duplicate_name")
		case errors.Is(err, store.ErrInvalid):
			middleware.SendJSONError(w, http.StatusBadRequest,
				err.Error(), "invalid_request_error", "bad_request")
		default:
			log.Printf("[users] update id=%d: %v", id, err)
			middleware.SendJSONError(w, http.StatusInternalServerError,
				"update failed", "server_error", "db_write_failed")
		}
		return
	}
	u, err := s.UserGet(id)
	if err != nil {
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"read back failed", "server_error", "db_read_failed")
		return
	}
	writeJSON(w, http.StatusOK, newUserDetail(u))
}

// ---- DELETE /api/admin/users/{id} ----------------------------------

// UsersDeleteHandler DELETE /api/admin/users/{id} → 204(软删 status=3)
// 决策 #2:表数据与 usage 流水全部保留,仅置状态;重复删 → 404。
// D26:唯一可用管理员不可删除 → 409 last_admin。
func UsersDeleteHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s := requireStoreDB(w)
	if s == nil {
		return
	}
	id := parseIDFromPath(w, r)
	if id == 0 {
		return
	}
	cur, err := s.UserGet(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			sendNotFound(w, "user not found")
			return
		}
		log.Printf("[users] delete preload id=%d: %v", id, err)
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"get user failed", "server_error", "db_read_failed")
		return
	}
	if guardLastOwner(w, s, cur, false, true) {
		return
	}
	if err := s.UserSoftDelete(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			sendNotFound(w, "user not found")
			return
		}
		log.Printf("[users] soft delete id=%d: %v", id, err)
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"delete failed", "server_error", "db_write_failed")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- GET /api/admin/users/{id}/usage -------------------------------

// UserUsageHandler GET /api/admin/users/{id}/usage?limit&offset
// 返回 {usage:[...], totals:{...}, total, limit, offset}(契约 §4.1)。
func UserUsageHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s := requireStoreDB(w)
	if s == nil {
		return
	}
	id := parseIDFromPath(w, r)
	if id == 0 {
		return
	}
	// 先确认 user 存在(软删用户视为不存在 → 404)
	u, err := s.UserGet(id)
	if err != nil || u.Status == store.UserDeleteStatus {
		if err == nil || errors.Is(err, store.ErrNotFound) {
			sendNotFound(w, "user not found")
			return
		}
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"get user failed", "server_error", "db_read_failed")
		return
	}

	limit, offset := parsePagination(r)

	usages, err := s.UsageListByUser(id, limit, offset)
	if err != nil {
		log.Printf("[users] usage list id=%d: %v", id, err)
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"list usage failed", "server_error", "db_read_failed")
		return
	}
	totals, err := s.UsageTotalsByUser(id)
	if err != nil {
		log.Printf("[users] usage totals id=%d: %v", id, err)
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"totals failed", "server_error", "db_read_failed")
		return
	}
	total, err := s.UsageCountByUser(id)
	if err != nil {
		log.Printf("[users] usage count id=%d: %v", id, err)
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"count failed", "server_error", "db_read_failed")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"usage":  usages,
		"totals": totals,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

// ---- POST /api/admin/users/{id}/charge(§8.3,D25) --------------------

type userChargeReq struct {
	Delta  *int64 `json:"delta"`
	Remark string `json:"remark"`
}

// UsersChargeHandler POST /api/admin/users/{id}/charge
//
// body {delta,remark?} → 200 {balance}(变更后余额)。
//   - delta == 0(或缺失)→ 400 no_fields(空操作无意义)
//   - delta > 0 → charge_logs.type=charge
//   - delta < 0 → charge_logs.type=manual_adjust(D25)且**不允许扣成负**
//   - source 恒为 manual;余额与流水由 store 保证同事务(X18)
//
// 用户不存在 / 已软删 → 404;会扣成负 → 400 insufficient_balance。
func UsersChargeHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s := requireStoreDB(w)
	if s == nil {
		return
	}
	id := parseIDFromPath(w, r)
	if id == 0 {
		return
	}
	var req userChargeReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		middleware.SendJSONError(w, http.StatusBadRequest,
			"invalid JSON body", "invalid_request_error", "bad_request")
		return
	}
	if req.Delta == nil || *req.Delta == 0 {
		middleware.SendJSONError(w, http.StatusBadRequest,
			"delta must be a non-zero integer", "invalid_request_error", "no_fields")
		return
	}
	delta := *req.Delta
	typ := store.ChargeTypeCharge
	if delta < 0 {
		typ = store.ChargeTypeManualAdjust // D25:扣款/纠错记为手动调整
	}
	remark := strings.TrimSpace(req.Remark)

	balance, err := s.UserAddBalance(id, delta, typ, store.ChargeSourceManual, remark)
	switch {
	case errors.Is(err, store.ErrInsufficientBalance):
		middleware.SendJSONError(w, http.StatusBadRequest,
			"insufficient balance: the adjustment would make the balance negative",
			"invalid_request_error", "insufficient_balance")
		return
	case errors.Is(err, store.ErrNotFound):
		sendNotFound(w, "user not found")
		return
	case err != nil:
		log.Printf("[users] charge id=%d delta=%d: %v", id, delta, err)
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"charge failed", "server_error", "db_write_failed")
		return
	}
	log.Printf("[users] charge id=%d delta=%d type=%s balance=%d", id, delta, typ, balance)
	writeJSON(w, http.StatusOK, map[string]any{"balance": balance})
}

// ---- POST /api/admin/users/{id}/password-reset(§8.3,D9) -------------

// adminResetPasswordLen 是后端随机生成的临时密码长度(契约 §8.3:16 位)。
const adminResetPasswordLen = 16

// adminResetCharset 是随机密码字符集:A-Za-z0-9。
const adminResetCharset = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// generateRandomPassword 用 crypto/rand 生成 n 位随机密码。
//
// 与 store.generateRedeemCode 同款**拒绝采样**:丢弃 >= 248 的字节
// (248 = 62×4),避免 v%62 的模偏差 —— 临时密码同样是凭据,分布要均匀。
func generateRandomPassword(n int) (string, error) {
	const maxAccept = 256 - (256 % len(adminResetCharset)) // 248
	out := make([]byte, 0, n)
	buf := make([]byte, n)
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("controller: generate random password: %w", err)
		}
		for _, v := range buf {
			if int(v) >= maxAccept {
				continue
			}
			out = append(out, adminResetCharset[int(v)%len(adminResetCharset)])
			if len(out) == n {
				break
			}
		}
	}
	return string(out), nil
}

type userPasswordResetReq struct {
	NewPassword *string `json:"new_password"`
}

// UsersPasswordResetHandler POST /api/admin/users/{id}/password-reset
//
// body {new_password?} → 200 {password}(**最终生效的明文**)。
//   - 未传 → 后端生成 16 位随机密码,仅在本次响应返回一次
//   - 传了 → 走 ValidatePassword(D19),不合规 → 400 weak_password
//
// 落库走 UserSetPassword(D9):token_version+1,该用户所有旧 JWT 立刻失效。
// ⚠️ 明文密码**绝不写日志**(日志只记 user_id 与"是否随机生成")。
func UsersPasswordResetHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s := requireStoreDB(w)
	if s == nil {
		return
	}
	id := parseIDFromPath(w, r)
	if id == 0 {
		return
	}
	var req userPasswordResetReq
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		middleware.SendJSONError(w, http.StatusBadRequest,
			"invalid JSON body", "invalid_request_error", "bad_request")
		return
	}

	// 先确认用户存在:免得白跑一次 bcrypt,也让 404 更明确
	u, err := s.UserGet(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			sendNotFound(w, "user not found")
			return
		}
		log.Printf("[users] password-reset preload id=%d: %v", id, err)
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"get user failed", "server_error", "db_read_failed")
		return
	}
	if u.Status == store.UserDeleteStatus {
		sendNotFound(w, "user not found")
		return
	}

	generated := req.NewPassword == nil
	plain := ""
	if generated {
		pw, err := generateRandomPassword(adminResetPasswordLen)
		if err != nil {
			log.Printf("[users] password-reset generate id=%d: %v", id, err)
			middleware.SendJSONError(w, http.StatusInternalServerError,
				"generate password failed", "server_error", "internal_error")
			return
		}
		plain = pw
	} else {
		plain = *req.NewPassword
		if err := ValidatePassword(plain); err != nil {
			middleware.SendJSONError(w, http.StatusBadRequest,
				err.Error(), "invalid_request_error", "weak_password")
			return
		}
	}

	hash, err := HashPassword(plain)
	if err != nil {
		log.Printf("[users] password-reset hash id=%d: %v", id, err)
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"hash password failed", "server_error", "internal_error")
		return
	}
	// 管理员重置出来的密码同理:经第三人之手,用户必须先改掉
	ver, err := s.UserSetPasswordWithForce(id, hash, true)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			sendNotFound(w, "user not found")
			return
		}
		log.Printf("[users] password-reset set id=%d: %v", id, err)
		middleware.SendJSONError(w, http.StatusInternalServerError,
			"set password failed", "server_error", "db_write_failed")
		return
	}
	// 连带吊销该用户所有启用中的业务令牌。
	//
	// 会话(JWT)与业务令牌(tokens)是两条独立凭据:只改密码 + 踢 JWT,
	// 泄露出去的 API Key 依然能继续跑量。密码被重置多半意味着"账号出过事",
	// 这时候留着旧令牌等于重置了个寂寞。失败不回滚密码(密码已换是更重要的半件事),
	// 只在响应里如实报 0 条,让管理员看到异常。
	revoked, rerr := s.TokenDisableAllForUser(id)
	if rerr != nil {
		log.Printf("[users] password-reset revoke tokens id=%d: %v", id, rerr)
	}
	// 刻意不打明文密码;仅记目标用户与来源
	log.Printf("[users] password-reset ok id=%d name=%q generated=%v token_version=%d revoked_tokens=%d(明文仅本次响应返回)",
		u.ID, u.Name, generated, ver, revoked)
	writeJSON(w, http.StatusOK, map[string]any{
		"password": plain,
		// 一次性吊销了几个令牌,前端据此提示
		"revoked_tokens": revoked,
	})
}
