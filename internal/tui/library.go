package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/updater"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/version"
)

type resource struct {
	kind              api.ResourceType
	id, title, detail string
}

var searchTypes = []string{"专辑", "单曲", "艺人"}

func (r resource) displayTitle(lang language) string {
	if r.title != "" || r.id == "" {
		return r.title
	}
	if r.kind == api.TypeAlbum {
		return fmt.Sprintf(lang.tr("专辑 %s"), r.id)
	}
	return fmt.Sprintf(lang.tr("单曲 %s"), r.id)
}

func (ui *app) rows() []row {
	switch current := ui.current(); current.page {
	case home:
		return []row{
			{ui.tr("下载"), qualityName(ui.prefs.Quality), func() {
				ui.push(download)
				ui.target = resource{}
				ui.editTarget()
			}},
			{ui.tr("搜索"), ui.tr("专辑 · 单曲 · 艺人"), ui.openSearch},
			{ui.tr("账户"), ui.sessionLabel(), func() { ui.push(account) }},
			{ui.tr("设置"), fmt.Sprintf(ui.tr("%d 路并发"), ui.prefs.Threads), func() { ui.push(settings) }},
			{ui.tr("更新"), version.Short(), func() { ui.push(updates) }},
			{ui.tr("退出"), "Q", ui.quit},
		}
	case account:
		return ui.accountRows()
	case download:
		title := ui.target.displayTitle(ui.language)
		if title == "" {
			title = ui.tr("链接或单曲 ID")
		}
		return []row{
			{ui.tr("曲目 / 专辑"), title, ui.editTarget},
			{ui.tr("音质"), qualityName(ui.prefs.Quality), ui.pickQuality},
			{ui.tr("目录"), ui.prefs.Output, ui.pickDirectory},
			{ui.tr("加入下载队列"), "", func() {
				if ui.target.id == "" {
					ui.editTarget()
					return
				}
				target := ui.target
				ui.withLogin(func() {
					if ui.enqueue(target, ui.prefs) {
						ui.back()
					}
				})
			}},
		}
	case settings:
		return ui.settingsRows()
	case updates:
		return ui.updateRows()
	case tasks:
		var items []row
		for _, task := range ui.jobs {
			items = append(items, row{task.name(ui.language), task.label(ui.language), func() { ui.jobActions(task) }})
		}
		return items
	case search, albums:
		var items []row
		if current.page == search {
			items = append(items, row{ui.tr("搜索" + searchTypes[ui.searchType]), ui.query, ui.openSearch})
		}
		for _, result := range current.results {
			items = append(items, row{result.title, result.detail, func() {
				if result.kind == api.TypeArtist {
					ui.find(result, ui.query, ui.searchType)
					return
				}
				ui.target = result
				ui.push(download).selected = 3
			}})
		}
		return items
	}
	return nil
}

func (ui *app) editTarget() {
	var prompt *dialog
	reject := func(note string) {
		prompt.note = ui.tr(note)
		prompt.field.selected = true
		ui.popup = prompt
	}
	ui.prompt(ui.tr("下载"), ui.tr("Qobuz 链接或单曲 ID"), "", false, func(value string) {
		value = strings.TrimSpace(value)
		kind, id, err := api.ParseURL(value)
		if err != nil {
			number, parseErr := strconv.ParseUint(value, 10, 64)
			if parseErr != nil || number == 0 {
				reject("请输入有效的专辑链接、单曲链接或单曲 ID")
				return
			}
			kind, id = api.TypeTrack, value
		}
		if kind != api.TypeTrack && kind != api.TypeAlbum {
			reject("当前支持单曲和专辑")
			return
		}
		ui.target = resource{kind: kind, id: id}
		ui.current().selected = 3
	})
	prompt = ui.popup
}

func (ui *app) openSearch() {
	kind := ui.searchType
	ui.prompt(ui.tr("搜索"), "", ui.query, false, func(value string) {
		ui.find(resource{}, strings.TrimSpace(value), kind)
	})
	ui.popup.note = searchTypes[kind]
	ui.popup.field.tab = func(index int) {
		if index < 0 {
			index = (kind + 1) % len(searchTypes)
		}
		kind = index
		ui.popup.note = searchTypes[kind]
	}
}

func (ui *app) find(artist resource, query string, kind int) {
	ui.withLogin(func() {
		ui.query, ui.searchType = query, kind
		var target *view
		if artist.id != "" {
			target = ui.push(albums)
			target.title = artist.title
		} else {
			for len(ui.stack) > 1 && ui.current().page != search {
				ui.back()
			}
			target = ui.current()
			if target.page != search {
				target = ui.push(search)
			}
			if target.cancel != nil {
				target.cancel()
			}
			target.title = ui.query
			target.selected, target.results = 0, nil
		}
		ui.queryCatalog(target, query, kind, artist.id, true)
	})
}

func (ui *app) queryCatalog(target *view, query string, kind int, artistID string, retry bool) {
	ctx, cancel := context.WithCancel(ui.ctx)
	target.loading, target.cancel = true, cancel
	client := ui.client
	ui.clientUsed = true
	lang := ui.language
	go func() {
		items, err := lang.lookup(client.WithContext(ctx), query, kind, artistID)
		ui.post(func() {
			if ctx.Err() != nil {
				return
			}
			cancel()
			target.loading = false
			if err != nil {
				if errors.Is(err, api.ErrTokenInvalid) && ui.client == client {
					ui.check.token = expiredToken
				}
				if retry && errors.Is(err, api.ErrTokenInvalid) && ui.client == client && ui.current() == target && ui.popup == nil {
					ui.client = nil
					ui.withLogin(func() { ui.queryCatalog(target, query, kind, artistID, false) })
					return
				}
				ui.notify(ui.explain(err))
				return
			}
			target.results = items
			if len(items) == 0 {
				ui.notify(ui.tr("没有找到相关结果"))
			} else if target.page == search {
				target.selected = 1
			}
		})
	}()
}

func (lang language) lookup(client *api.Client, query string, kind int, artistID string) ([]resource, error) {
	const limit = 30
	var items []resource
	var records []api.AlbumMetadata
	switch {
	case artistID != "":
		result, err := client.GetArtistAlbums(artistID, limit, 0)
		if err != nil {
			return nil, err
		}
		records = result.Albums.Items
	case kind == 0:
		result, err := client.SearchAlbums(query, limit)
		if err != nil {
			return nil, err
		}
		records = result.Albums.Items
	case kind == 1:
		result, err := client.SearchTracks(query, limit)
		if err != nil {
			return nil, err
		}
		for _, track := range result.Tracks.Items {
			title := track.Title
			if track.Version != "" {
				title += " (" + track.Version + ")"
			}
			info := fmt.Sprintf("%s  %d:%02d", track.Performer.Name, track.Duration/60, track.Duration%60)
			items = append(items, resource{api.TypeTrack, strconv.Itoa(track.ID), title, info})
		}
	case kind == 2:
		result, err := client.SearchArtists(query, limit)
		if err != nil {
			return nil, err
		}
		for _, artist := range result.Artists.Items {
			items = append(items, resource{api.TypeArtist, strconv.Itoa(artist.ID), artist.Name, fmt.Sprintf(lang.tr("%d 张专辑"), artist.AlbumsCount)})
		}
	}
	for _, album := range records {
		title := album.Title
		if album.Version != "" {
			title += " (" + album.Version + ")"
		}
		info := album.Artist.Name
		if album.HiresStreamable {
			info += "  Hi-Res"
		}
		items = append(items, resource{api.TypeAlbum, album.ID, title, info})
	}
	return items, nil
}

func (ui *app) pickQuality() {
	var choices []row
	for _, id := range []int{5, 6, 7, 27} {
		choices = append(choices, row{qualityName(id), "", func() { ui.prefs.Quality = id }})
	}
	ui.choose(ui.tr("下载音质"), "", choices...)
	for index, choice := range choices {
		if choice.title == qualityName(ui.prefs.Quality) {
			ui.popup.selected = index
		}
	}
}

func (ui *app) pickDirectory() {
	ui.prompt(ui.tr("下载目录"), "", ui.prefs.Output, false, func(value string) {
		ui.prefs.Output = strings.Trim(strings.TrimSpace(value), "\"")
		if ui.prefs.Output == "" {
			ui.prefs.Output = "."
		}
	})
}

func (ui *app) settingsRows() []row {
	return []row{
		{ui.tr("默认音质"), qualityName(ui.prefs.Quality), ui.pickQuality},
		{ui.tr("下载目录"), ui.prefs.Output, ui.pickDirectory},
		{ui.tr("专辑并发"), strconv.Itoa(ui.prefs.Threads), func() {
			ui.prompt(ui.tr("并发数"), "1 – 10", strconv.Itoa(ui.prefs.Threads), false, func(value string) {
				count, err := strconv.Atoi(value)
				if err != nil || count < 1 || count > 10 {
					ui.notify(ui.tr("并发数应为 1 – 10"))
					return
				}
				ui.prefs.Threads = count
			})
		}},
		{ui.tr("连接方式"), ui.route(), func() {
			if ui.options.DisableProxySite {
				ui.notify(ui.tr("启动参数已指定直连"))
				return
			}
			if ui.pending() != nil {
				ui.notify(ui.tr("请在队列完成后切换连接方式"))
				return
			}
			ui.prefs.NoCDN = !ui.prefs.NoCDN
			ui.client = nil
			ui.check = accountCheck{}
		}},
		{ui.tr("语言 / Language"), ui.languageName(), ui.pickLanguage},
		{ui.tr("保存为默认设置"), "", func() {
			if err := config.SavePreferences(ui.prefs); err != nil {
				ui.notify(ui.tr("保存失败，请检查配置文件"))
				return
			}
			ui.notify(ui.tr("设置已保存"))
		}},
	}
}

func (ui *app) updateRows() []row {
	if ui.installing {
		return []row{{ui.tr("安装中"), ui.updateStatus, nil}}
	}
	if ui.release != nil && ui.release.HasUpdate {
		return []row{{ui.tr("安装更新"), ui.release.LatestVersion, func() {
			ui.choose(ui.tr("安装更新"), version.Short()+" → "+ui.release.LatestVersion,
				row{ui.tr("返回"), "", nil}, row{ui.tr("确认安装"), "", ui.install})
		}}}
	}
	return []row{{ui.tr("检查更新"), ui.tr(ui.updateStatus), func() {
		if ui.updateProxyError != nil {
			ui.notify(ui.tr("代理设置无效"))
			return
		}
		cdn := !ui.options.DisableProxySite && !ui.prefs.NoCDN
		ui.wait(ui.tr("检查更新"), func() func() {
			release, err := updater.CheckForUpdate(cdn)
			return func() {
				if err != nil {
					ui.notify(ui.tr("检查更新失败"))
					return
				}
				ui.release = release
				if !release.HasUpdate {
					ui.updateStatus = "已是最新版本"
				}
			}
		})
	}}}
}

func (ui *app) install() {
	release := ui.release.ReleaseInfo
	asset, err := release.GetPlatformAsset()
	if err != nil {
		ui.notify(ui.tr("此平台暂无安装包"))
		return
	}
	ui.installing = true
	ui.updateStatus = "0%"
	go func() {
		last := -1
		err := updater.DownloadAndApply(asset, release.TagName, func(current, total int64) {
			if total <= 0 {
				return
			}
			percent := int(current * 100 / total)
			if percent != last {
				last = percent
				ui.post(func() { ui.updateStatus = fmt.Sprintf("%d%%", percent) })
			}
		})
		ui.post(func() {
			ui.installing = false
			if err != nil {
				ui.notify(ui.tr("安装失败"))
				return
			}
			ui.release = nil
			ui.updateStatus = "安装完成，请重启应用"
			ui.notify(ui.tr(ui.updateStatus))
		})
	}()
}
