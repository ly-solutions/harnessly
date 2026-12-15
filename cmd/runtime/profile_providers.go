package main

import (
	"encoding/json"
	"strings"

	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/settingsctl"
)

// Explicit transfer avoids treating an empty registry on a fresh machine as
// a remote deletion. The safe enforces ownership and connections-shared.
func providerTransferItem(d deps, svc *extproviders.Service) settingsctl.Item {
	remote := func() *secrets.Remote {
		sf := safeFor(d)
		if sf.where.Mode != safeModeHub {
			return nil
		}
		r, _ := sf.store.Primary.(*secrets.Remote)
		return r
	}
	return settingsctl.Item{Key: "sync.providers", Section: locale.Pick("Machines", "Машины"), Kind: settingsctl.KindEnum,
		Title: locale.Pick("Transfer API providers", "Перенос API-провайдеров"),
		Description: locale.Pick("Publish on the source, then import on the destination. Only HTTPS accounts with safe references, no subscriptions or proxies.",
			"На исходной машине опубликуйте список, на новой импортируйте. Только HTTPS-аккаунты со ссылками на сейф. Подписки и прокси исключены."),
		Shown: func() bool { return remote() != nil },
		Options: func() []settingsctl.Option {
			return []settingsctl.Option{
				{Value: "idle", Label: locale.Pick("No action", "Нет действия")},
				{Value: "publish", Label: locale.Pick("Replace my hub list", "Заменить мой список в хабе")},
				{Value: "import", Label: locale.Pick("Add missing accounts", "Добавить недостающие аккаунты")},
			}
		},
		Get: func() (string, error) { return "idle", nil },
		Set: func(v string) error {
			r := remote()
			if r == nil {
				return &settingsctl.Said{Message: locale.Pick("Hub safe required", "Нужен сейф хаба")}
			}
			if v == "publish" {
				list, err := svc.PortableAccounts()
				if err != nil {
					return err
				}
				if len(list) == 0 {
					return &settingsctl.Said{Message: locale.Pick("No portable API accounts", "Нет переносимых API-аккаунтов")}
				}
				b, err := json.Marshal(list)
				if err != nil {
					return err
				}
				return r.WriteSys(secrets.SysProviders, string(b))
			}
			raw, err := r.ReadSys(secrets.SysProviders)
			if err != nil {
				return err
			}
			var accounts []extproviders.Declared
			if json.Unmarshal([]byte(raw), &accounts) != nil || len(accounts) == 0 || len(accounts) > extproviders.MaxProviders {
				return &settingsctl.Said{Message: locale.Pick("Invalid account list", "Некорректный список аккаунтов")}
			}
			if err := svc.ImportMissing(accounts); err != nil {
				if extproviders.ReasonOf(err) == extproviders.ReasonSecretUnbound {
					// Only the person can grant access. Never silently rebind a safe entry.
					ask := providerSecretAsk(safeFor(d))
					for _, a := range accounts {
						if a.Key == "provider-"+a.ID+"-key" && strings.HasPrefix(a.BaseURL, "https://") && svc.Secrets.Has(a.Key) && !svc.Bound(a.Key, extproviders.OriginOf(a.BaseURL)) {
							ask(a.Key, extproviders.OriginOf(a.BaseURL), locale.Pick("Confirm this API provider's server, then repeat import.", "Подтвердите сервер API-провайдера и повторите импорт."))
						}
					}
				}
				return &settingsctl.Said{Message: extProviderMessage(extproviders.ReasonOf(err))}
			}
			return nil
		}}
}
