// message_directory.go：组合根适配管理员/用户只读目录（消息中心聊天成员校验/展示）。
package main

import (
	"context"
	"errors"

	"github.com/netyilei/netyadmin/internal/kernel/module"
	identityapi "github.com/netyilei/netyadmin/internal/modules/identity/api"
	messageapi "github.com/netyilei/netyadmin/internal/modules/message/api"
	usersapi "github.com/netyilei/netyadmin/internal/modules/users/api"
)

// directoryStatusEnabled 是目录端口 Status 契约的启用值（identity/api 与
// users/api 同口径：1=enabled 2=disabled）。
const directoryStatusEnabled = 1

type messageDirectory struct{ registry *module.Registry }

var _ messageapi.PrincipalDirectory = messageDirectory{}

func (d messageDirectory) Lookup(ctx context.Context, principalType, id string) (messageapi.PrincipalProfile, error) {
	switch principalType {
	case "admin":
		port, err := module.ResolveAs[identityapi.Identity](d.registry.Services, "identity.Service")
		if err != nil {
			return messageapi.PrincipalProfile{}, messageapi.ErrDirectoryUnavailable
		}
		p, err := port.Profile(ctx, id)
		if err != nil {
			if errors.Is(err, identityapi.ErrNotFound) {
				return messageapi.PrincipalProfile{}, messageapi.ErrPrincipalNotFound
			}
			return messageapi.PrincipalProfile{}, err
		}
		return messageapi.PrincipalProfile{
			Type: "admin", ID: p.ID, Username: p.Username, Name: p.Name, AvatarURL: p.AvatarURL,
			Disabled: int(p.Status) != directoryStatusEnabled,
		}, nil
	case "user":
		port, err := module.ResolveAs[usersapi.Users](d.registry.Services, "users.Users")
		if err != nil {
			return messageapi.PrincipalProfile{}, messageapi.ErrDirectoryUnavailable
		}
		u, err := port.Get(ctx, id)
		if err != nil {
			if errors.Is(err, usersapi.ErrNotFound) {
				return messageapi.PrincipalProfile{}, messageapi.ErrPrincipalNotFound
			}
			return messageapi.PrincipalProfile{}, err
		}
		return messageapi.PrincipalProfile{
			Type: "user", ID: u.ID, Username: u.Username, Name: u.Username,
			Disabled: int(u.Status) != directoryStatusEnabled,
		}, nil
	default:
		return messageapi.PrincipalProfile{}, messageapi.ErrPrincipalNotFound
	}
}

// LookupMany 批量目录查询（按类型单次跨模块批量取；不存在者缺席）。
func (d messageDirectory) LookupMany(ctx context.Context, principalType string, ids []string) (map[string]messageapi.PrincipalProfile, error) {
	out := make(map[string]messageapi.PrincipalProfile, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	switch principalType {
	case "admin":
		port, err := module.ResolveAs[identityapi.Identity](d.registry.Services, "identity.Service")
		if err != nil {
			return nil, messageapi.ErrDirectoryUnavailable
		}
		profiles, err := port.Profiles(ctx, ids)
		if err != nil {
			return nil, err
		}
		for id, p := range profiles {
			out[id] = messageapi.PrincipalProfile{
				Type: "admin", ID: p.ID, Username: p.Username, Name: p.Name, AvatarURL: p.AvatarURL,
				Disabled: int(p.Status) != directoryStatusEnabled,
			}
		}
	case "user":
		port, err := module.ResolveAs[usersapi.Users](d.registry.Services, "users.Users")
		if err != nil {
			return nil, messageapi.ErrDirectoryUnavailable
		}
		users, err := port.GetMany(ctx, ids)
		if err != nil {
			return nil, err
		}
		for id, u := range users {
			out[id] = messageapi.PrincipalProfile{
				Type: "user", ID: u.ID, Username: u.Username, Name: u.Username,
				Disabled: int(u.Status) != directoryStatusEnabled,
			}
		}
	}
	return out, nil
}
