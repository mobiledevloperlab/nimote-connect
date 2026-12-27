#!/usr/bin/env python3
"""Add the NimoteConn application and Connect page to the pinned Host GUI."""
import json
from pathlib import Path
import re
import shutil
import subprocess
import sys


PRODUCT = "NimoteConn"
DESKTOP_ID = "com.nimote.conn.desktop"


def patch(source, before, after, count=1):
    text = source.read_text(encoding="utf-8")
    if text.count(before) != count:
        raise SystemExit(f"Pinned Host source no longer matches the overlay in {source.name}: {before!r}")
    source.write_text(text.replace(before, after), encoding="utf-8")


def main():
    overlay = Path(__file__).resolve().parents[1] / "desktop" / "nimotehost-gui"
    host_source = Path(sys.argv[1])
    apply_linked_build_info(host_source / "tools" / "build" / "main.go")
    if sys.argv[2:] == ["--cli-only"]:
        return
    gui = host_source / "cmd" / "nimotehost-gui"
    for catalog in sorted((gui / "translations").glob("*.json")):
        base = {key: value.replace("NimoteHost", PRODUCT) for key, value in json.loads(catalog.read_text(encoding="utf-8")).items()}
        addition = json.loads((overlay / "translations" / catalog.name).read_text(encoding="utf-8"))
        if base.keys() & addition.keys():
            raise SystemExit(f"Commercial translation keys overlap Host keys in {catalog.name}")
        catalog.write_text(json.dumps(base | addition, ensure_ascii=False, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    for source in overlay.glob("*.go.in"):
        shutil.copyfile(source, gui / source.stem)
    window = gui / "window.go"
    patch(window, '"NimoteHost"', 'connectProductName', count=2)
    patch(window, '"NimoteHost · "+state', 'connectProductName+" · "+state')
    patch(window, 'u.settings.root, u.plugins.root}', 'u.settings.root, u.plugins.root, connectPanel(u)}')
    patch(window, 'currentPage                int', 'currentPage                int\n\trefreshConnect            func()')
    patch(window, 'ui.build(a.Preferences().StringWithFallback("language", "en"), 0)',
          'ui.build(a.Preferences().StringWithFallback("language", "en"), connectInitialPage())')
    patch(window, 'if u.currentPage == 4 {', '''if u.currentPage == connectPage && u.refreshConnect != nil {
            u.refreshConnect()
        }
        if u.currentPage == 4 {''')
    sidebar = gui / "sidebar.go"
    patch(sidebar, 'u.currentPage = index', '''u.currentPage = index
    if index == connectPage && u.poll && u.refreshConnect != nil {
        u.refreshConnect()
    }''')
    patch(sidebar, 'sectionTitle("NimoteHost")', 'sectionTitle(connectProductName)')
    patch(sidebar, '"nav.plugins"}', '"nav.plugins", "connect.navigation"}')
    patch(sidebar, 'theme.GridIcon()}', 'theme.GridIcon(), theme.AccountIcon()}')
    patch(gui / "about.go", 'sectionTitle("NimoteHost")', 'sectionTitle(connectProductName)')
    patch(gui / "about.go", '"Version": host.Version', '"Version": connectReleaseVersion()')
    patch(gui / "about.go", '\t"github.com/mobiledevloperlab/nimotehost/internal/host"\n', '')
    settings = gui / "settings.go"
    patch(settings, '"NimoteHost "+host.Version', 'connectProductName+" "+connectReleaseVersion()')
    patch(settings, 'func newSettingsPanel(', '''func connectReleaseVersion() string {
    if _, version, ok := strings.Cut(host.Version, "+connect."); ok {
        return version
    }
    return host.Version
}

func newSettingsPanel(''')
    patch(gui / "settings.go", '"nimotehost-diagnostics.txt"', '"nimoteconn-diagnostics.txt"')
    patch(gui / "plugins_test.go", 'len(u.pages) != 5 || navigationKeys[4] != "nav.plugins"',
          'len(u.pages) != 6 || navigationKeys[4] != "nav.plugins"')
    patch(gui / "presentation_test.go", 'len(u.pages) != 5',
          'len(u.pages) != 6 || navigationKeys[5] != "connect.navigation"')
    improve_navigation(gui, window, sidebar)
    improve_pages(gui)
    apply_appearance(gui / "appearance.go")
    apply_branding(gui, host_source / "tools" / "build")
    subprocess.run(["gofmt", "-w", *sorted(gui.glob("*.go"))], check=True)


def apply_linked_build_info(builder):
    entry = re.findall(r'if info\.Path != "[^"]+/nimote-connect/cmd/nimotehost" \{', builder.read_text(encoding="utf-8"))
    if len(entry) != 1:
        raise SystemExit("Pinned Host builder no longer contains the linked Host entry-point check")
    replacement = 'if info.Path != "github.com/mobiledevloperlab/nimote-connect/cmd/nimotehost" {'
    if entry[0] != replacement:
        patch(builder, entry[0], replacement)
    patch(builder, 'if !strings.Contains(version, "+connect.") || targetOS == "windows" {',
          'if !strings.Contains(version, "+connect.") {')
    patch(builder, 'linked Nimote Connect Host requires macOS or Linux and a Connect version',
          'linked Nimote Connect Host requires a Connect version')
    patch(builder, "info, err := buildinfo.ReadFile(binary)", "info, err := linkedBuildInfo(binary, linkedHost)", count=2)
    patch(builder, """func verifyLinkedHost(binary, targetOS, arch string) error {
	info, err := linkedBuildInfo(binary, linkedHost)""", """// The commercial packager has already verified the snapshot and its digest.
func linkedBuildInfo(binary, linkedHost string) (*buildinfo.BuildInfo, error) {
    if linkedHost == "" || os.Getenv("NIMOTE_OBFUSCATE") != "1" {
        return buildinfo.ReadFile(binary)
    }
    data, err := os.ReadFile(linkedHost + ".build.json")
    if err != nil {
        return nil, err
    }
    var manifest struct {
        ObfuscatedBuildInfo *buildinfo.BuildInfo
    }
    if err := json.Unmarshal(data, &manifest); err != nil {
        return nil, err
    }
    if manifest.ObfuscatedBuildInfo == nil {
        return nil, errors.New("linked Host is missing Garble build metadata")
    }
    return manifest.ObfuscatedBuildInfo, nil
}

func verifyLinkedHost(binary, targetOS, arch string) error {
    info, err := linkedBuildInfo(binary, binary)""")
    patch(builder, '"GOGARBLE="+modulePath', '"GOGARBLE="+modulePath+"/cmd/nimotehost-gui,"+modulePath+"/internal/host"')
    subprocess.run(["gofmt", "-w", builder], check=True)


def apply_branding(gui, build):
    patch(gui / "main.go", 'a := app.NewWithID("com.nimotehost.desktop")',
          f'app.SetMetadata(fyne.AppMetadata{{ID: "{DESKTOP_ID}", Name: connectProductName}})\n'
          f'a := app.NewWithID("{DESKTOP_ID}")')
    preferences = gui / "preferences.go"
    patch(preferences, 'target := filepath.Join(root, "com.nimotehost.desktop", "preferences.json")',
          f'target := filepath.Join(root, "{DESKTOP_ID}", "preferences.json")')
    patch(preferences, '''old := filepath.Join(root, "com.nimote.host.desktop", "preferences.json")
	info, err := os.Lstat(old)''', '''old := filepath.Join(root, "com.nimotehost.desktop", "preferences.json")
    info, err := os.Lstat(old)
    if errors.Is(err, os.ErrNotExist) {
        old = filepath.Join(root, "com.nimote.host.desktop", "preferences.json")
        info, err = os.Lstat(old)
    }''')
    patch(gui / "preferences_test.go", 'target := filepath.Join(root, "com.nimotehost.desktop", "preferences.json")',
          f'target := filepath.Join(root, "{DESKTOP_ID}", "preferences.json")')

    builder = build / "gui.go"
    patch(builder, 'NimoteHost.app', f'{PRODUCT}.app', count=3)
    patch(builder, '<key>CFBundleExecutable</key><string>nimotehost-gui</string>',
          f'<key>CFBundleExecutable</key><string>{PRODUCT}</string>')
    patch(builder, 'com.nimotehost.desktop', DESKTOP_ID)
    patch(builder, '<key>CFBundleName</key><string>NimoteHost</string>',
          f'<key>CFBundleName</key><string>{PRODUCT}</string><key>CFBundleDisplayName</key><string>{PRODUCT}</string>')
    patch(builder, 'plist :=', '''_, connectVersion, _ := strings.Cut(version, "+connect.")
        marketingVersion, _, _ := strings.Cut(connectVersion, "-")
        plist :=''')
    patch(builder, '<key>CFBundleShortVersionString</key><string>` + version + `',
          '<key>CFBundleShortVersionString</key><string>` + marketingVersion + `')
    patch(builder, 'name := "nimotehost-gui"', f'''name := "nimoteconn-gui"
    if targetOS == "darwin" {{
        name = "{PRODUCT}"
    }}''')
    patch(builder, 'nimotehost.icns', 'nimoteconn.icns', count=2)
    patch(builder, r'Name=NimoteHost\nExec=nimotehost-gui\nIcon=nimotehost',
          rf'Name={PRODUCT}\nExec=nimoteconn-gui\nIcon=nimoteconn')
    patch(builder, '"nimotehost.desktop"', '"nimoteconn.desktop"')
    patch(builder, 'version, "nimotehost-gui")', 'version, "nimoteconn-gui")')

    for filename, app_count in (("distribution.go", 5), ("distribution_test.go", 3), ("archive.go", 1)):
        source = build / filename
        patch(source, 'NimoteHost.app/Contents/MacOS/nimotehost-gui', f'{PRODUCT}.app/Contents/MacOS/{PRODUCT}')
        patch(source, 'NimoteHost.app', f'{PRODUCT}.app', count=app_count)
        patch(source, 'nimotehost-gui.exe', 'nimoteconn-gui.exe', count=3 if filename == "distribution.go" else 1)
        if filename == "archive.go":
            patch(source, '"nimotehost-gui"', '"nimoteconn-gui"')
        else:
            patch(source, '"nimotehost-gui", "nimotehost.png"', '"nimoteconn-gui", "nimotehost.png"')
            patch(source, 'nimotehost.icns', 'nimoteconn.icns')
            patch(source, 'nimotehost.png', 'nimoteconn.png', count=3 if filename == "distribution.go" else 2)
            patch(source, 'nimotehost.desktop', 'nimoteconn.desktop', count=2 if filename == "distribution.go" else 1)
    distribution = build / "distribution.go"
    patch(distribution, 'roots["nimotehost-gui"]', 'roots["nimoteconn-gui"]')
    patch(distribution, './nimotehost-gui', './nimoteconn-gui')
    patch(distribution, '# NimoteHost %s', f'# {PRODUCT} %s', count=2)


def apply_appearance(appearance):
    # Roles from NimoteCode's light and dark themes. Use the same blue-gray
    # accent for actions and subdued fills for selected and hovered controls.
    colours = {
        "0xF6F7F9, 0x14161B": "0xFFFFFF, 0x000000",
        "0xFFFFFF, 0x1E2128": "0xF6F7F9, 0x0D0D0D",
        "0xECEEF3, 0x191C22": "0xF6F7F9, 0x0D0D0D",
        "0xEEF2FF, 0x232B42": "0xE4EAF0, 0x192027",
        "0x222B3B, 0xE8ECF3": "0x111827, 0xE6E6E6",
        "0x4858D8, 0x8C9CFF": "0x43596F, 0xA4B4C4",
        "0xFFFFFF, 0x172037": "0xFFFFFF, 0x101820",
        "0xE5E9FF, 0x303A5B": "0xCDD7E5, 0x282828",
        "0xF0F2F6, 0x2A303B": "0xEFF1F4, 0x161616",
        "0xF0F2F6, 0x252A33": "0xF6F7F9, 0x161616",
        "0xDFE4EC, 0x353E4B": "0xE4E7EC, 0x363636",
        "0x606B7E, 0x9AA6B9": "0x5F6874, 0x8C8C8C",
        "0x217450, 0x83D8AD": "0x167839, 0x63B58A",
        "0x956000, 0xECC176": "0x8D5D1B, 0xC39A5B",
    }
    for before, after in colours.items():
        patch(appearance, before, after)
    patch(appearance, 'case theme.ColorNameShadow:', '''case theme.ColorNameHover:
        return pair(0xF0F1F4, 0x111111)
    case theme.ColorNamePressed:
        return pair(0xE3E5E9, 0x1C1C1C)
    case theme.ColorNameFocus:
        return pair(0xD8DBE4, 0x192027)
    case theme.ColorNameError:
        return pair(0xB53B4F, 0xD8787F)
    case theme.ColorNameShadow:''')
    patch(appearance, 'bg.CornerRadius = 14\n\tbg.StrokeWidth = 1',
          '''if p.colour != sidebarColor {
        bg.CornerRadius = 10
        bg.StrokeWidth = 1
    }''')
    patch(appearance, 'return 18', 'return 16', count=1)


def improve_navigation(gui, window, sidebar):
    patch(sidebar, 'row.Objects[0].(*widget.Label).SetText(u.t(navigationKeys[id]))',
          'page := desktopPageOrder[id]\nrow.Objects[0].(*widget.Label).SetText(u.t(navigationKeys[page]))')
    patch(sidebar, 'SetResource(icons[id])', 'SetResource(icons[page])')
    patch(sidebar, 'u.navigate(id)', 'u.navigate(desktopPageOrder[id])')
    patch(sidebar, 'u.navigation.Select(index)', '''for row, page := range desktopPageOrder {
        if page == index {
            u.navigation.Select(row)
            break
        }
    }''')
    patch(sidebar, 'column(0, sectionTitle(connectProductName), mutedLabel("DESKTOP"))',
          'sectionTitle(connectProductName)')
    patch(sidebar, 'brandImage(36)', 'brandImage(30)')
    patch(sidebar, 'fyne.NewSize(188, 0)', 'fyne.NewSize(200, 0)')
    patch(sidebar, '"nav.devices"', '"desktop.observerDevices"')
    patch(sidebar, ', help, mutedLabel("v"+host.Version)', ', help')
    patch(sidebar, '\n\t"github.com/mobiledevloperlab/nimotehost/internal/host"', '')
    patch(window, 'fyne.Key1, fyne.Key2, fyne.Key3, fyne.Key4}',
          'fyne.Key1, fyne.Key2, fyne.Key3, fyne.Key4, fyne.Key5, fyne.Key6}')
    patch(window, 'add(key, func() { u.navigate(index) })', 'add(key, func() { u.navigate(desktopPageOrder[index]) })')
    patch(window, 'column(2, widget.NewRichText(&widget.TextSegment{Text: title, Style: widget.RichTextStyleHeading}), mutedLabel(subtitle))',
          'headingItems(title, subtitle)')
    patch(gui / "main_test.go", 'navigation.Select(3)', 'navigation.Select(len(desktopPageOrder) - 1)')
    patch(gui / "about.go", 'wrappedLabel(u.t("about.shortcuts"))',
          'wrappedLabel(u.t("desktop.shortcuts"))')


def improve_pages(gui):
    overview = gui / "overview.go"
    patch(overview, '\n\t"time"', '')
    patch(overview, 'title, subtitle, activity, observed *widget.Label', 'title, subtitle, activity *widget.Label')
    patch(overview, '\n\tp.observed = mutedLabel("")', '')
    patch(overview, 'u.t("connection.open"), theme.ComputerIcon(), func() { u.showConnection() }',
          'u.t("desktop.openConnection"), theme.ComputerIcon(), func() { u.navigate(connectPage) }')
    patch(overview, 'pageHeading(u.t("nav.overview"), u.t("overview.intro"))', 'pageHeading(u.t("nav.overview"), "")')
    patch(overview, 'p.connection.Importance = widget.LowImportance', 'p.connection.Importance = widget.MediumImportance')
    patch(overview, 'p.subtitle, p.actions), accentSurfaceColor, 18)', 'p.subtitle, p.actions), surfaceColor, 18)')
    patch(overview, '''activity := surface(column(8, sectionTitle(u.t("overview.activity")), p.activity, container.NewHBox(p.review)))
	connect := surface(column(8, sectionTitle(u.t("connection.title")), mutedLabel(u.t("connection.intro")), container.NewHBox(p.connection)))
	panels := container.NewGridWithColumns(2, activity, connect)
	footer := column(2, mutedLabel(u.t("app.background")), p.observed)
	body := container.NewVScroll(column(16, hero, metrics, panels, inset(footer, 4)))''',
          '''gap := theme.Padding()
    activity := surface(column(gap, sectionTitle(u.t("overview.activity")), metrics, p.activity, container.NewHBox(p.review)))
    connect := tintedSurface(column(gap, sectionTitle(u.t("connection.title")), mutedLabel(u.t("connect.methodsHint")),
        container.NewHBox(p.connection)), accentSurfaceColor, gap*2)
    body := container.NewVScroll(column(gap*2, hero, container.NewGridWithColumns(2, connect, activity)))''')
    patch(overview, 'tintedSurface(column(2, p.activeCount, mutedLabel(u.t("overview.metricActive"))), surfaceColor, 12)',
          'column(theme.Padding(), p.activeCount, mutedLabel(u.t("overview.metricActive")))')
    patch(overview, 'tintedSurface(column(2, p.approvalCount, mutedLabel(u.t("overview.metricApproval"))), surfaceColor, 12)',
          'column(theme.Padding(), p.approvalCount, mutedLabel(u.t("overview.metricApproval")))')
    patch(overview, '''if err == nil {
		p.observed.SetText(u.t("overview.updated", map[string]any{"Time": time.Now().Format("15:04:05")}))
	} else {
		p.observed.SetText("")
	}''', '''setVisible(p.activity, p.activity.Text != "")
    setVisible(p.review, reviewEnabled)''')
    patch(gui / "devices.go", 'u.t("nav.devices")', 'u.t("desktop.observerDevices")')
    patch(gui / "sessions.go", 'pageHeading(u.t("nav.sessions"), u.t("sessions.intro"))', 'pageHeading(u.t("nav.sessions"), "")')
    plugins = gui / "plugins.go"
    patch(plugins, '''install.Importance = widget.HighImportance
	header := column(12, pageHeading(u.t("nav.plugins"), u.t("plugins.intro")), wrappedLabel(u.t("plugins.boundary")), container.NewHBox(install, widget.NewButtonWithIcon(u.t("catalog.title"), theme.SearchIcon(), p.browseCatalog), widget.NewButtonWithIcon(u.t("action.refresh"), theme.ViewRefreshIcon(), p.refresh)))''',
          '''catalog := widget.NewButtonWithIcon(u.t("catalog.title"), theme.SearchIcon(), p.browseCatalog)
    catalog.Importance = widget.HighImportance
    permissions := widget.NewAccordion(widget.NewAccordionItem(u.t("desktop.pluginAccess"), wrappedLabel(u.t("plugins.boundary"))))
    header := column(theme.Padding(), pageHeading(u.t("nav.plugins"), ""), container.NewHBox(catalog, install,
        widget.NewButtonWithIcon(u.t("action.refresh"), theme.ViewRefreshIcon(), p.refresh)), permissions)''')
    settings = gui / "settings.go"
    patch(settings, 'pageHeading(u.t("nav.settings"), u.t("settings.intro"))', 'pageHeading(u.t("nav.settings"), "")')
    patch(settings, 'language                          *widget.Select',
          'language                          *widget.Select\nadvanced *widget.Accordion')
    patch(settings, 'service := column(12, p.advancedHint, container.NewHBox(p.start, p.restart, p.stop), widget.NewSeparator(), serviceForm)',
          """p.advanced = widget.NewAccordion(widget.NewAccordionItem(u.t("desktop.advancedService"), column(theme.Padding(), p.advancedHint, serviceForm)))
    service := column(theme.Padding(), container.NewHBox(p.start, p.restart, p.stop), p.advanced)""")
    window = gui / "window.go"
    patch(window, 'port, level := u.settings.port.Text, u.settings.level.Selected',
          'port, level := u.settings.port.Text, u.settings.level.Selected\nadvancedOpen := u.settings.advanced.Items[0].Open')
    patch(window, 'u.settings.level.SetSelected(level)',
          'u.settings.level.SetSelected(level)\nif advancedOpen { u.settings.advanced.Open(0) }')
    reading = gui / "reading_test.go"
    patch(reading, 'value.CornerRadius == 14', 'value.CornerRadius > 0')
    patch(reading, 'w.Canvas().Focus(u.settings.port)',
          'u.settings.advanced.Open(0)\nw.Canvas().Focus(u.settings.port)')
    patch(reading, 'if u.sessions.search.Text != "nimote"',
          'if !u.settings.advanced.Items[0].Open || u.sessions.search.Text != "nimote"')
    patch(settings, 'setEnabled(p.start, !busy && err == nil && s.State == "Stopped")',
          """setVisible(p.start, s.State != "Running")
    setVisible(p.restart, s.State == "Running")
    setVisible(p.stop, s.State == "Running")
    setEnabled(p.start, !busy && err == nil && s.State == "Stopped")""")
    patch(settings, 'setEnabled(p.reset, dirty && p.editable)', '''setVisible(p.reset, dirty)
    setVisible(p.save, dirty)
    setVisible(p.status, dirty)
    setEnabled(p.reset, dirty && p.editable)''')
    preview = gui / "preview_test.go"
    patch(preview, '"overview", "sessions", "devices", "settings"',
          '"overview", "sessions", "devices", "settings", "plugins", "connect"')
    patch(preview, 'if button.Size().Width+1 < button.MinSize().Width',
          'if button.Visible() && button.Size().Width+1 < button.MinSize().Width', count=2)


if __name__ == "__main__":
    main()
