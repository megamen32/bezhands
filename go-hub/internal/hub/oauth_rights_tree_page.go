package hub

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// The rights tree of the rights screen (agreed with the owner 2026-12-12):
// other connections, one rule for every machine, new machines on demand,
// and a folded list of machines, each with "configure separately".
// Everything below renders; what the fields mean is decided by
// parseOAuthRightsTree and oauthRightsProfile.

type oauthTreeOption struct {
	Value, Label string
	Disabled     bool
}

// oauthTreeSegment is pure: one row of switches as named radios.
func oauthTreeSegment(name, label, value string, options ...oauthTreeOption) string {
	var out strings.Builder
	out.WriteString(`<span class="row"><b>` + label + `</b><span class="seg" data-field="` + html.EscapeString(name) + `">`)
	for _, option := range options {
		fmt.Fprintf(&out, `<label><input type="radio" name="%s" value="%s"%s%s>%s</label>`,
			html.EscapeString(name), html.EscapeString(option.Value), checked(option.Value == value), disabled(option.Disabled), html.EscapeString(option.Label))
	}
	out.WriteString(`</span></span>`)
	return out.String()
}

func checked(on bool) string {
	if on {
		return " checked"
	}
	return ""
}

func disabled(on bool) string {
	if on {
		return " disabled"
	}
	return ""
}

func oauthTreeWhere(rule oauthMachineRule) string {
	if len(rule.Folders) != 0 {
		return "folders"
	}
	return "all"
}

// oauthTreeRuleHTML is pure: the three questions of one rule under the field
// prefix of its scope. Without the write scope commands and editing are off.
func oauthTreeRuleHTML(lang browserLocale, scope string, writable bool, initial oauthMachineRule) string {
	return `<div class="rule" data-scope="` + html.EscapeString(scope) + `">` +
		oauthTreeSegment(scope+"commands", lang.text("Commands", "Команды"), boolValue(initial.Commands), oauthTreeOption{"off", lang.text("Cannot run", "не запускать"), false}, oauthTreeOption{"on", lang.text("Can run", "запускать"), !writable}) +
		oauthTreeSegment(scope+"files", lang.text("Files", "Файлы"), initial.Files, oauthTreeOption{oauthFilesNone, lang.text("None", "нет"), false}, oauthTreeOption{oauthFilesRead, lang.text("Read", "читать"), false}, oauthTreeOption{oauthFilesEdit, lang.text("Read and edit", "читать и изменять"), !writable}) +
		oauthTreeSegment(scope+"where", lang.text("Where", "Где"), oauthTreeWhere(initial), oauthTreeOption{"all", lang.text("Machine settings", "по настройкам машины"), false}, oauthTreeOption{"folders", lang.text("Folders", "папки"), false}) +
		fmt.Sprintf(`<textarea class="folders" name="%s" rows="2" placeholder="/home/user/project">%s</textarea>`, html.EscapeString(scope+"folders"), html.EscapeString(strings.Join(initial.Folders, "\n"))) +
		`</div>`
}

func boolValue(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// oauthTreeMachine is one machine of the folded list.
type oauthTreeMachine struct {
	Identity, Name, OS string
}

// oauthTreeMachines lists the verified machines as the screen shows them.
func oauthTreeMachines(agents map[string]Agent) []oauthTreeMachine {
	var machines []oauthTreeMachine
	for _, identity := range oauthTreeIdentities(agents) {
		target, err := oauthMachineTarget(identity, agents)
		if err != nil {
			continue
		}
		agent := agents[target]
		name := agent.Name
		if name == "" {
			name = strings.TrimPrefix(target, "shell:")
		}
		os := firstNonEmpty(textOf(agent.Meta["platform"]), textOf(agent.Meta["os"]), textOf(agent.Meta["goos"]))
		machines = append(machines, oauthTreeMachine{Identity: identity, Name: name, OS: os})
	}
	return machines
}

func textOf(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

// oauthTreeSaveChoices always creates connection-specific rights.
func oauthTreeSaveChoices(profiles map[string]AccessProfile) string {
	return `<input type="hidden" name="` + oauthTreeSave + `" value="` + oauthTreeSaveNew + `">`
}

func oauthOwnerDelegationSummary(lang browserLocale) string {
	return lang.text("Can issue new owner connections, with authority over profiles, roles, and privileged connections and access to the entire fleet.", "Может выдавать новым подключениям роль владельца: управление профилями, ролями и привилегированными подключениями, доступ ко всему флоту.")
}

// oauthTreeDelegateChoices is pure: the profiles a connection that manages
// other connections may be given as its ceiling, pinned to the revision the owner sees.
func oauthTreeDelegateChoices(lang browserLocale, profiles map[string]AccessProfile) string {
	var out strings.Builder
	out.WriteString(`<option value="">` + lang.text("None — view and revoke only", "Нет — только просмотр и отзыв") + `</option>`)
	for _, id := range sortedOAuthKeys(profiles) {
		profile := profiles[id]
		if oauthOwnerDelegableProfile(profile) {
			fmt.Fprintf(&out, `<option value="%s:%d" data-mode="%s" data-owner="%t">`+lang.text("%s (version %d)", "%s (версия %d)")+`</option>`, html.EscapeString(id), profile.Version, html.EscapeString(profile.AccessMode), oauthUnrestrictedOwnerProfile(profile), html.EscapeString(profile.Name), profile.Version)
		}
	}
	return out.String()
}

func oauthTreeDelegateEmpty(profiles map[string]AccessProfile) bool {
	for _, profile := range profiles {
		if oauthOwnerDelegableProfile(profile) {
			return false
		}
	}
	return true
}

// renderOAuthRightsTree is the rights tree with its behaviour.
func (s *Server) renderOAuthRightsTree(r *http.Request, form url.Values, scope string, agents map[string]Agent, profiles map[string]AccessProfile) string {
	lang := browserLanguage(r)
	writable := scopeCanExec(scope)
	top := oauthMachineRule{Files: oauthFilesRead}
	if writable {
		top = oauthMachineRule{Commands: true, Files: oauthFilesEdit}
	}
	var machines strings.Builder
	for _, machine := range oauthTreeMachines(agents) {
		id := html.EscapeString(machine.Identity)
		title := html.EscapeString(machine.Name)
		if machine.OS != "" {
			title += ` <span class="os">` + html.EscapeString(machine.OS) + `</span>`
		}
		machines.WriteString(`<details class="fold machine" data-identity="` + id + `" data-name="` + html.EscapeString(machine.Name) + `"><summary>` + title +
			` <span class="muted own-note"></span></summary><div class="inherited"></div>` +
			`<label class="fine"><input type="checkbox" name="machine_` + id + `" ` + lang.text("checked> Allow access to this machine", "checked> У подключения есть доступ к этой машине") + `</label>` +
			`<label class="fine"><input type="checkbox" name="own_` + id + `"` + lang.text("> Set permissions for this machine separately", "> Настроить эту машину отдельно") + `</label>` +
			`<div class="own">` + oauthTreeRuleHTML(lang, "m_"+machine.Identity+"_", writable, top) + `</div></details>`)
	}
	none := ""
	if oauthTreeMachines(agents) == nil {
		none = `<p class="muted">` + lang.text("No approved machines.", "Подтверждённых машин нет.") + `</p>`
	}
	empty, ownerOption := "", ""
	if writable {
		ownerOption = `<option value="owner-full" data-owner="true">` + lang.text("Full owner access", "Полный доступ владельца") + `</option>`
	}
	if oauthTreeDelegateEmpty(profiles) {
		empty = `<span class="muted">` + lang.text("No eligible profiles for standard connections.", "Нет подходящих профилей для обычных подключений.") + `</span>`
	}
	return reconnectHidden("onboarding_token", s.oauthOnboardingToken(r, form)) + `<div id="rights-tree">
<div class="level">` + lang.text("1 · Other connections", "1 · Другие подключения") + `</div>
	<label class="fine"><input type="checkbox" name="` + oauthTreeManage + `"` + lang.text("> View and revoke standard connections. Choose issuance permissions separately.", "> Видеть и отзывать обычные подключения; отдельно выбрать права для выдачи") + `</label>
<label class="fine delegate" id="rights-delegate" hidden>` + lang.text("Profile this connection can apply or issue <select name=", "Профиль, который это подключение может применять или выдавать <select name=") + `"` + oauthTreeDelegate + `" id="rights_delegate" disabled>` +
		oauthTreeDelegateChoices(lang, profiles) + ownerOption + `</select>` + empty + `</label>
<label class="fine" hidden><input type="checkbox" id="rights_delegate_owner" name="rights_delegate_owner" disabled> ` + lang.text("I confirm delegation of the owner role.", "Подтверждаю передачу роли владельца.") + ` ` + oauthOwnerDelegationSummary(lang) + `</label>
<div class="level">` + lang.text("2 · Permissions", "2 · Права") + `</div>
<div class="box common">` + oauthTreeRuleHTML(lang, oauthTreePrefix, writable, top) + `<p class="muted">` + lang.text("Commands can access all files on the machine. Folder restrictions do not limit them. To browse files without running commands, select “Folders” and enter paths. Without explicit paths, browsing is limited to folders allowed by the machine.", "Команды видят все файлы машины — папки их не ограничивают. Для просмотра файлов без команд выберите «Папки» и укажите пути. Без явных путей просмотр ограничен папками, разрешёнными на машине.") + `</p>
<label class="fine"><input type="checkbox" name="` + oauthTreeNew + `"` + lang.text("> Include new machines as soon as they are approved", "> Применять и к новым машинам флота — доступ появится сразу после их одобрения") + `</label><label class="fine" id="future-confirm" hidden><input type="checkbox" name="future_machines_ack" disabled> ` + lang.text("I confirm access to machines approved in the future", "Подтверждаю доступ к будущим одобренным машинам") + `</label></div>
<details class="fold" id="rights-machines"><summary>` + lang.text("Machines —", "Машины —") + ` <span id="rights-machine-count"></span> <span class="muted">` + lang.text("Use the permissions above by default", "по умолчанию действуют права сверху") + `</span></summary>` + none + machines.String() + `</details>
` + oauthTreeSaveChoices(profiles) + `
<p class="error" id="rights-error" role="alert" hidden></p>
</div>
<script>
document.addEventListener('DOMContentLoaded', () => {
 const root = document.getElementById('rights-tree');
 if (!root) return;
 const writable = ` + fmt.Sprint(writable) + `;
 const top = root.querySelector('[data-scope="rights_"]');
 const seg = (rule, field) => rule.querySelector('.seg[data-field="' + rule.dataset.scope + field + '"]');
 const value = el => { const on = el.querySelector('input:checked'); return on ? on.value : ''; };
 const pick = (el, v) => { for (const input of el.querySelectorAll('input')) input.checked = input.value === v; };
 const ruleText = rule => {
  const c = value(seg(rule, 'commands')) === 'on', f = value(seg(rule, 'files')), w = value(seg(rule, 'where'));
  const paths = rule.querySelector('textarea').value.trim().split('\n').filter(Boolean).join(', ');
  const files = {none: '` + lang.text("files: no access", "файлы: нет") + `', read: '` + lang.text("files: read", "файлы: читать") + `', edit: '` + lang.text("files: read and edit", "файлы: читать и изменять") + `'}[f] + (f === 'none' ? '' : w === 'folders' ? ' (' + (paths || '` + lang.text("enter folders", "укажите папки") + `') + ')' : '` + lang.text(", browsing follows machine settings", ", просмотр по настройкам машины") + `');
  return (c ? '` + lang.text("commands: allowed", "команды: запуск") + `' : '` + lang.text("commands: not allowed", "команды: нет") + `') + ' · ' + files;
 };
 const syncRule = rule => {
  const cmds = seg(rule, 'commands'), files = seg(rule, 'files'), where = seg(rule, 'where');
  const c = value(cmds), f = value(files), w = value(where);
  const all = f === 'edit' && w === 'all';
  for (const i of cmds.querySelectorAll('input')) i.disabled = i.value === 'on' && (!writable || !all);
  for (const i of files.querySelectorAll('input')) i.disabled = (i.value === 'edit' && !writable) || (c === 'on' && i.value !== 'edit');
  for (const i of where.querySelectorAll('input')) i.disabled = c === 'on' && i.value === 'folders';
  const area = rule.querySelector('textarea');
  area.hidden = !(f !== 'none' && w === 'folders');
  area.disabled = area.hidden;
 };
 const show = () => {
  syncRule(top);
  const manage = root.querySelector('input[name="` + oauthTreeManage + `"]').checked;
  const future = root.querySelector('input[name="` + oauthTreeNew + `"]').checked;
  const confirm = root.querySelector('#future-confirm');
  confirm.hidden = !future;
  confirm.querySelector('input').disabled = !future;
  confirm.querySelector('input').required = future;
  if (!future) confirm.querySelector('input').checked = false;
  const delegate = root.querySelector('#rights_delegate');
  delegate.disabled = !manage;
  const owner = root.querySelector('#rights_delegate_owner');
  owner.disabled = !writable || !!root.closest('[hidden]') || !manage || delegate.selectedOptions[0]?.dataset.owner !== 'true';
  owner.parentElement.hidden = owner.disabled;
  owner.required = !owner.disabled && delegate.value === 'owner-full';
  if (owner.disabled) owner.checked = false;
  root.querySelector('#rights-delegate').hidden = !manage;
  const included = [], own = [];
  for (const machine of root.querySelectorAll('.machine')) {
   const has = machine.querySelector('input[name^="machine_"]').checked;
   const separate = has && machine.querySelector('input[name^="own_"]').checked;
   const rule = machine.querySelector('.rule');
   machine.classList.toggle('excluded', !has);
   machine.querySelector('input[name^="own_"]').disabled = !has;
   if (!separate) machine.querySelector('input[name^="own_"]').checked = false;
   for (const field of ['commands', 'files', 'where']) for (const i of seg(rule, field).querySelectorAll('input')) i.disabled = true;
   rule.querySelector('textarea').disabled = true;
   if (separate) syncRule(rule);
   machine.querySelector('.inherited').textContent = separate ? '` + lang.text("This machine has its own permissions", "Отдельная настройка этой машины") + `' : '` + lang.text("Permissions inherited from above:", "Права сверху:") + ` ' + ruleText(top);
   machine.querySelector('.own-note').textContent = separate ? '` + lang.text("· separate permissions", "· отдельно") + `' : '';
   if (has) (separate ? own : included).push(machine.dataset.name);
  }
  const total = root.querySelectorAll('.machine').length;
  const noun = (n, one, few, many) => n % 10 === 1 && n % 100 !== 11 ? one : n % 10 >= 2 && n % 10 <= 4 && (n % 100 < 12 || n % 100 > 14) ? few : many;
  root.querySelector('#rights-machine-count').textContent = total + ' ' + noun(total, '` + lang.text("machine", "машина") + `', '` + lang.text("machines", "машины") + `', '` + lang.text("machines", "машин") + `') + '` + lang.text(", configured separately:", ", отдельно:") + ` ' + own.length;
  const escape = text => String(text).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
  const list = items => '<ul>' + items.map(i => '<li>' + escape(i) + '</li>').join('') + '</ul>';
  let tree = '';
  if (included.length) tree += '<li><b>` + lang.text("All machines", "Все машины") + `</b> (' + included.length + '): ' + escape(ruleText(top)) + list(included) + '</li>';
  else if (!own.length) tree += '<li><b>` + lang.text("Machines", "Машины") + `</b>` + lang.text(": no machines selected", ": нет выбранных машин") + `</li>';
  for (const machine of root.querySelectorAll('.machine')) {
   if (machine.querySelector('input[name^="machine_"]').checked && machine.querySelector('input[name^="own_"]').checked) tree += '<li><b>' + escape(machine.dataset.name) + '</b> ` + lang.text("— separate permissions", "— отдельно") + `' + list([ruleText(machine.querySelector('.rule'))]) + '</li>';
  }
  if (root.querySelector('input[name="` + oauthTreeNew + `"]').checked) tree += '<li><b>` + lang.text("New machines in the fleet", "Новые машины флота") + `</b>' + list([ruleText(top)]) + '</li>';
  const ceiling = manage && delegate.value && !owner.required ? '` + lang.text(", new connections are limited to profile «", ", новые подключения — не шире профиля «") + `' + delegate.selectedOptions[0].textContent + '»' : '';
  const issuance = owner.checked ? '; ` + oauthOwnerDelegationSummary(lang) + `' : ceiling ? (delegate.selectedOptions[0].dataset.mode === 'readonly' ? '` + lang.text("; can issue read-only connections", "; выдача только на чтение") + `' : '` + lang.text("; can issue connections within the selected profile", "; выдача в рамках выбранного профиля") + `') + ceiling : '` + lang.text("; cannot issue permissions", "; выдача прав недоступна") + `';
  tree += '<li><b>` + lang.text("Other connections", "Другие подключения") + `</b>' + list([manage ? '` + lang.text("view and revoke", "просмотр и отзыв") + `' + issuance : '` + lang.text("Cannot manage", "не управляет") + `']) + '</li>';
  const effect = document.getElementById('rights-effect');
  if (effect && !root.closest('[hidden]')) effect.innerHTML = '` + lang.text("Result", "Итог") + `<ul>' + tree + '</ul>';
 };
 root.addEventListener('change', event => {
  const input = event.target;
  if (input.id === 'rights_delegate') root.querySelector('#rights_delegate_owner').checked = false;
  if (input.name && input.name.startsWith('own_')) {
   const rule = input.closest('.machine').querySelector('.rule');
   if (input.checked) for (const field of ['commands', 'files', 'where']) pick(seg(rule, field), value(seg(top, field)));
  }
  show();
 });
 root.addEventListener('input', show);
 show();
});
</script>`
}

// oauthMachineRightsLine is one machine of the "now" table.
type oauthMachineRightsLine struct {
	Name string
	Rule string
}

// oauthProfileRule is pure: the rule the profile names for one target/tool
// pair; an exact pair wins over a wildcard pair.
func oauthProfileRule(profile AccessProfile, target, tool string) (AccessToolRule, bool) {
	for _, rule := range profile.ToolRules {
		if rule.Target == target && rule.Tool == tool {
			return rule, true
		}
	}
	for _, rule := range profile.ToolRules {
		if (rule.Target == target || rule.Target == "*") && (rule.Tool == tool || rule.Tool == "*") {
			return rule, true
		}
	}
	return AccessToolRule{}, false
}

// oauthProfileAllows is pure: does the profile let this target call this tool?
// With rules present every call needs one; a per-machine denial wins.
func oauthProfileAllows(profile AccessProfile, target, tool string) bool {
	if slices.Contains(profile.DeniedTools, target+"/"+tool) {
		return false
	}
	allowed := slices.Contains(profile.AllowedTools, "*") || slices.Contains(profile.AllowedTools, tool) ||
		slices.Contains(profile.AllowedTools, target+"/"+tool) || slices.Contains(profile.AllowedTools, target+"/*")
	if !allowed {
		return false
	}
	_, named := oauthProfileRule(profile, target, tool)
	return len(profile.ToolRules) == 0 || named
}

// oauthProfileMachineRights is pure: the per-machine lines of a rights tree
// profile as the "now" table lists them; nil for a profile without rules.
func oauthProfileMachineRights(lang browserLocale, profile AccessProfile, agents map[string]Agent) []oauthMachineRightsLine {
	if len(profile.ToolRules) == 0 {
		return nil
	}
	var lines []oauthMachineRightsLine
	line := func(name, target string) {
		commands, files := lang.text("commands: not allowed", "команды: нет"), lang.text("files: no access", "файлы: нет")
		if oauthProfileAllows(profile, target, "shell_exec") {
			commands = lang.text("commands: allowed", "команды: запуск")
		}
		if oauthProfileAllows(profile, target, "file_editor") {
			files = lang.text("files: read and edit", "файлы: читать и изменять")
			if rule, named := oauthProfileRule(profile, target, "file_editor"); named && len(rule.Actions) != 0 {
				files = lang.text("files: read only", "файлы: только читать")
			}
		}
		if folders := profile.TargetFolders[profile.TargetIdentities[target]]; len(folders) != 0 {
			files += lang.text(", folders: ", ", папки: ") + strings.Join(folders, ", ")
		} else if oauthProfileAllows(profile, target, "system_inspect") {
			files += lang.text(" · browsing: ", " · просмотр: ") + oauthInspectionScope(lang, profile)
		}
		lines = append(lines, oauthMachineRightsLine{Name: name, Rule: commands + " · " + files})
	}
	for _, target := range profile.AllowedTargets {
		if !strings.HasPrefix(target, "shell:") {
			continue
		}
		name := strings.TrimPrefix(target, "shell:")
		if agent, known := agents[target]; known && agent.Name != "" {
			name = agent.Name
		}
		line(name, target)
	}
	if profile.ApprovedFleet {
		line(lang.text("New machines in the fleet", "Новые машины флота"), "*")
	}
	return lines
}

func oauthInspectionScope(lang browserLocale, p AccessProfile) string {
	if p.ReadRoots != nil && len(p.TargetFolders) == 0 {
		if len(*p.ReadRoots) == 0 {
			return lang.text("Reading is not allowed", "чтение запрещено")
		}
		return strings.Join(*p.ReadRoots, ", ")
	}
	if p.InspectAllFiles && p.AccessMode == accessModeFull && p.ApprovalMode != approvalModeReadOnly && !filesystemACLActive(p) {
		return lang.text("No folder restrictions on supported machines", "без ограничения папок на совместимых машинах")
	}
	return lang.text("Only folders allowed by the machine", "только папки, разрешённые на машине")
}

func oauthInspectionWarnings(lang browserLocale, p AccessProfile, agents map[string]Agent) string {
	if !p.InspectAllFiles || filesystemACLActive(p) || p.AccessMode != accessModeFull || p.ApprovalMode == approvalModeReadOnly {
		return ""
	}
	var missing []string
	for _, machine := range oauthTreeMachines(agents) {
		target, _ := oauthMachineTarget(machine.Identity, agents)
		if p.ID != "" && (!oauthProfileAllows(p, target, "system_inspect") || (!p.ApprovedFleet && !slices.Contains(p.AllowedTargets, "*") && !slices.Contains(p.AllowedTargets, target))) {
			continue
		}
		if intFromAny(agents[target].Meta["filesystem_acl_version"]) < fullInspectionACLVersion {
			missing = append(missing, machine.Name)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return `<tr><td>` + lang.text("File browsing unavailable", "Просмотр недоступен") + `</td><td>` + lang.text("Update BezHands on these machines:", "Обновите BezHands на машинах:") + ` ` + html.EscapeString(strings.Join(missing, ", ")) + `</td></tr>`
}

func oauthProfileRows(lang browserLocale, profile AccessProfile, agents map[string]Agent) string {
	row := func(name, value string) string {
		return `<tr><td>` + html.EscapeString(name) + `</td><td>` + html.EscapeString(value) + `</td></tr>`
	}
	summary := oauthProfileSummary(lang, profile, agents)
	rows := row(lang.text("Machines", "Машины"), summary.Machines) + row(lang.text("Commands", "Команды"), summary.Commands) + row(lang.text("Files", "Файлы"), summary.Files) + row(lang.text("Other connections", "Другие подключения"), summary.Manage)
	if perMachine := oauthProfileMachineRights(lang, profile, agents); len(perMachine) != 0 {
		rows = row(lang.text("Other connections", "Другие подключения"), summary.Manage)
		for _, machine := range perMachine {
			rows += row(machine.Name, machine.Rule)
		}
	} else if oauthProfileAllows(profile, "*", "system_inspect") || profile.ReadRoots != nil {
		rows += row(lang.text("File browsing", "Просмотр файлов"), oauthInspectionScope(lang, profile))
	}
	if oauthProfileAllows(profile, "*", "file_transfer") && !filesystemACLActive(profile) {
		rows += row(lang.text("File transfer", "Передача файлов"), lang.text("Only folders allowed by the machine", "только папки, разрешённые на машине"))
	}
	if profile.WriteRoots != nil && len(profile.TargetFolders) == 0 {
		paths := strings.Join(*profile.WriteRoots, ", ")
		if paths == "" {
			paths = lang.text("Writing is not allowed", "запись запрещена")
		}
		rows += row(lang.text("File writing", "Запись файлов"), paths)
	}
	return rows + oauthInspectionWarnings(lang, profile, agents)
}

// oauthCurrentRights is pure: the "now" table of a connection — a connection
// without a profile has the full access of its registration.
func oauthCurrentRights(lang browserLocale, client oauthClientMetadata, profiles map[string]AccessProfile, agents map[string]Agent) string {
	row := func(name, value string) string {
		return `<tr><td>` + html.EscapeString(name) + `</td><td>` + html.EscapeString(value) + `</td></tr>`
	}
	table := func(rows string) string { return `<table class="rights">` + rows + `</table>` }
	if client.ProfileID == "" || oauthHasOwnerRole(client) {
		manage := lang.text("Cannot manage", "не управляет")
		role := ""
		if client.Role == "owner" {
			role = row(lang.text("Connection role", "Роль подключения"), lang.text("Owner", "владелец"))
		}
		if client.Role == "owner" || client.Role == "admin" {
			manage = lang.text("Can manage", "управляет")
		}
		p := AccessProfile{AccessMode: accessModeFull, InspectAllFiles: oauthHasOwnerRole(client)}
		return table(role + row(lang.text("Other connections", "Другие подключения"), manage) + row(lang.text("Machines", "Машины"), lang.text("All, including new ones", "все, включая новые")) +
			row(lang.text("Commands", "Команды"), lang.text("Can run", "запускать")) + row(lang.text("Files", "Файлы"), lang.text("Read and edit", "читать и изменять")) + row(lang.text("File browsing", "Просмотр файлов"), oauthInspectionScope(lang, p)) + oauthInspectionWarnings(lang, p, agents) + row(lang.text("File transfer", "Передача файлов"), lang.text("Only folders allowed by the machine", "только папки, разрешённые на машине")))
	}
	profile, bound := profiles[client.ProfileID]
	if !bound {
		return table(row(lang.text("Profile", "Профиль"), lang.text("Assigned profile not found", "назначенный профиль не найден")))
	}
	if client.Role == "owner" && !client.Onboarded && !filesystemACLActive(profile) {
		profile.InspectAllFiles = true
	}
	rows := oauthProfileRows(lang, profile, agents)
	if client.Delegate == nil && client.Onboarded {
		rows = strings.Replace(rows, row(lang.text("Other connections", "Другие подключения"), oauthProfileSummary(lang, profile, agents).Manage), row(lang.text("Other connections", "Другие подключения"), lang.text("Cannot manage", "не управляет")), 1)
	}
	if client.Delegate != nil && oauthProfileAllows(profile, "hub", "access_clients") {
		management := lang.text("View and revoke; cannot issue permissions", "просмотр и отзыв; выдача прав недоступна")
		if client.Delegate.allowsOwner(profiles[client.Delegate.ProfileID]) {
			management = lang.text("View and revoke; ", "просмотр и отзыв; ") + oauthOwnerDelegationSummary(lang)
		} else if p, ok := profiles[client.Delegate.ProfileID]; ok && p.Version == client.Delegate.ProfileVersion && oauthOwnerDelegableProfile(p) {
			management = lang.text("View and revoke; can issue connections within profile «", "просмотр и отзыв; выдача в рамках профиля «") + p.Name + "»"
		}
		rows = strings.Replace(rows, row(lang.text("Other connections", "Другие подключения"), oauthProfileSummary(lang, profile, agents).Manage), row(lang.text("Other connections", "Другие подключения"), management), 1)
	}
	return table(row(lang.text("Profile", "Профиль"), profile.Name) + rows)
}
