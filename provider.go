package main

// Сервисы замера скорости. Все бесплатные и без ключей:
//
//   - Cloudflare — speed.cloudflare.com, тот же API, что у speed.cloudflare.net;
//     сеть точек присутствия по всему миру, по умолчанию.
//   - M-Lab — Measurement Lab (NDT7 поверх WebSocket), его же показывает
//     поиск Google по запросу «speed test». Тест идёт по времени (~10 с на
//     направление), объёмы из настроек не используются. M-Lab публикует
//     результаты, включая IP-адрес, как открытые данные.
//   - LibreSpeed — открытый проект, серверы держат волонтёры; ближайший
//     сервер выбирается по пингу из публичного списка.

const (
	provCloudflare = "cloudflare"
	provMLab       = "mlab"
	provLibre      = "librespeed"
)

// providerIDs — порядок в меню и в панели.
var providerIDs = []string{provCloudflare, provMLab, provLibre}

func validProvider(id string) bool {
	switch id {
	case provCloudflare, provMLab, provLibre:
		return true
	}
	return false
}

// providerName — имя сервиса для интерфейса (имя собственное, без перевода).
func providerName(id string) string {
	switch id {
	case provMLab:
		return "M-Lab"
	case provLibre:
		return "LibreSpeed"
	}
	return "Cloudflare"
}

// providerHintKey — ключ i18n с короткой пометкой о сервисе для настроек.
func providerHintKey(id string) string {
	switch id {
	case provMLab:
		return "prov_hint_mlab"
	case provLibre:
		return "prov_hint_libre"
	}
	return "prov_hint_cf"
}
