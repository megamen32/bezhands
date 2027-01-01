import { number, t } from "./i18n";
import { useEffect, useRef, useState } from "react";
import { filterToolGroups, groupToolSources, machineSelection, sourceIsAtRoot, type Selection, type SelectionKind, type ToolSource, type ToolTreeFilter } from "./profileToolTreeModel";
import "./ProfileToolTree.css";

export type { Selection, ToolSource } from "./profileToolTreeModel";
export type Kind = SelectionKind;

export type ProfileToolTreeProps = {
  sources: ToolSource[];
  onSource: (target: string, kind: Kind, checked: boolean) => void;
  onTool: (target: string, tool: string, kind: Kind, checked: boolean) => void;
  onMachine?: (machineId: string, checked: boolean) => void;
  rootSupported?: boolean;
  disabled?: boolean;
  catalogComplete?: boolean;
};

function SourceCheckbox({ label, value, onChange, disabled, toggle = false }: {
  label: string;
  value: Selection;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
  toggle?: boolean;
}) {
  const ref = useRef<HTMLInputElement>(null);
  useEffect(() => { if (ref.current) ref.current.indeterminate = value === "partial"; });
  return <label className={toggle ? "profile-tree-toggle" : "profile-tree-checkbox"}>
    <input ref={ref} type="checkbox" aria-label={label} aria-checked={value === "partial" ? "mixed" : value === "all"}
      checked={value === "all"} disabled={disabled} onChange={(event) => { if (!disabled) onChange(event.target.checked); }} />
    <span aria-hidden="true" />
  </label>;
}

function Chevron({ open }: { open: boolean }) {
  return <svg className={open ? "is-open" : ""} width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" aria-hidden="true"><path d="m9 6 6 6-6 6" /></svg>;
}

export function ProfileToolTree({ sources, onSource, onTool, onMachine, rootSupported = true, disabled = false, catalogComplete = true }: ProfileToolTreeProps) {
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<ToolTreeFilter>("all");
  const [openMachines, setOpenMachines] = useState<Record<string, boolean>>({});
  const [openSources, setOpenSources] = useState<Record<string, boolean>>({});
  const [limits, setLimits] = useState<Record<string, number>>({});
  const groups = groupToolSources(sources, t("profileTree.other-sources"));
  const activeFilter = rootSupported ? filter : filter === "root" ? "all" : filter;
  const visibleGroups = filterToolGroups(groups, query, activeFilter);
  const grouped = new Map(groups.map((group) => [group.id, group]));
  const originals = new Map(sources.map((source) => [source.target, source]));
  const filtering = Boolean(query.trim()) || activeFilter !== "all";
  const filters: { id: ToolTreeFilter; label: string; count: number }[] = [
    { id: "all", label: t("callLog.all"), count: sources.length },
    { id: "allowed", label: t("profileTree.allowed"), count: sources.filter((source) => source.allowed !== "none").length },
    ...(rootSupported ? [{ id: "root" as const, label: t("profileTree.root"), count: sources.filter(sourceIsAtRoot).length }] : []),
  ];
  const resetView = () => { setOpenMachines({}); setOpenSources({}); setLimits({}); };

  return <section className={`profile-tool-tree${rootSupported ? "" : " profile-tree-no-root"}`} aria-label={t("profileTree.heading")}>
    <div className="profile-tree-toolbar">
      <label className="profile-tree-search">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><circle cx="11" cy="11" r="7" /><path d="m20 20-4-4" /></svg>
        <input type="search" aria-label={t("profileTree.search")} placeholder={t("profileTree.search-hint")} value={query}
          onChange={(event) => { setQuery(event.target.value); resetView(); }} />
      </label>
      <div className="profile-tree-filters" role="group" aria-label={t("profileTree.filter")}>
        {filters.map((item) => <button key={item.id} type="button" aria-pressed={activeFilter === item.id}
          onClick={() => { setFilter(item.id); resetView(); }}>{item.label} <span aria-hidden="true">{number(item.count)}</span></button>)}
      </div>
      {rootSupported && <span className="profile-tree-root-heading">{t("profileTree.root-heading")}</span>}
    </div>
    <p className="profile-tree-note">{t("profileTree.scope-note")}</p>
    {filtering && <p className="profile-tree-note">{t("profileTree.filter-note")}</p>}
    {!catalogComplete && <p className="profile-tree-note" role="status">{t("profileTree.incomplete")}</p>}
    {!visibleGroups.length && <p className="profile-tree-empty" role="status">{filtering ? t("profileTree.no-results") : t("profiles.no-data")}</p>}
    <div className="profile-tree-scroll">
      <div className="profile-tree-groups">
        {visibleGroups.map((group, groupIndex) => {
          const originalGroup = grouped.get(group.id)!;
          const expanded = openMachines[group.id] ?? (filtering || groupIndex === 0);
          const selected = originalGroup.sources.filter((source) => source.allowed !== "none").length;
          const value = machineSelection(originalGroup.sources);
          const limit = limits[group.id] ?? 6;
          const preferredOpen = group.sources.find((source) => source.allowed === "partial" || source.root === "partial")?.target ?? group.sources[0]?.target;
          return <div key={group.id} className="profile-tree-machine" role="group" aria-label={group.machineId ? t("profileTree.machine", { name: group.name }) : group.name}>
            <div className="profile-tree-machine-heading">
              <button type="button" className="profile-tree-expand" aria-expanded={expanded} aria-label={t(group.machineId ? (expanded ? "profileTree.collapse-machine" : "profileTree.expand-machine") : (expanded ? "profileTree.collapse-group" : "profileTree.expand-group"), { name: group.name })}
                onClick={() => setOpenMachines((current) => ({ ...current, [group.id]: !expanded }))}><Chevron open={expanded} /></button>
              {group.machineId && onMachine && <SourceCheckbox label={t("profileTree.machine-access", { name: group.name })} value={value}
                disabled={disabled || !catalogComplete} onChange={(checked) => onMachine(group.machineId!, checked)} />}
              <svg className="profile-tree-machine-icon" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><rect x="3" y="4" width="18" height="7" rx="2" /><rect x="3" y="13" width="18" height="7" rx="2" /></svg>
              <strong className="profile-tree-machine-name">{group.name}</strong>
              <span className="profile-tree-squares" role="img" aria-label={t("profileTree.source-summary", { total: originalGroup.sources.length, selected })}>
                {originalGroup.sources.map((source) => <span key={source.target} title={source.name || source.target} className={`is-${source.allowed}`} />)}
              </span>
              <span className={`profile-tree-count is-${value}`}>{t("profileTree.counts", { selected, total: originalGroup.sources.length })}</span>
              {rootSupported && <span className="profile-tree-root-spacer" />}
            </div>
            {expanded && <div className="profile-tree-machine-sources">
              {group.sources.slice(0, limit).map((source) => {
                const original = originals.get(source.target)!;
                const sourceExpanded = openSources[source.target] ?? (filtering || source.target === preferredOpen);
                const name = source.name || source.target;
                return <div role="group" aria-label={source.target} key={source.target} className={`profile-tool-source${source.online ? "" : " profile-tool-offline"}`}>
                  <div className="profile-tree-source-heading">
                    <button type="button" className="profile-tree-expand" aria-expanded={sourceExpanded} aria-label={t(sourceExpanded ? "profileTree.collapse-mcp" : "profileTree.expand-mcp", { name })}
                      onClick={() => setOpenSources((current) => ({ ...current, [source.target]: !sourceExpanded }))}><Chevron open={sourceExpanded} /></button>
                    <SourceCheckbox label={t("profileTree.access", { id: source.target })} value={source.allowed} disabled={disabled}
                      onChange={(checked) => onSource(source.target, "allowed", checked)} />
                    <span className="profile-tree-source-icon" aria-hidden="true">{name.charAt(0).toLocaleUpperCase()}</span>
                    <span className="profile-tree-source-name" title={source.target}><strong>{name}</strong>
                      {!source.online && <small>{original.tools.length ? t("profileTree.offline-cached") : t("profileTree.offline-no-cache")}</small>}</span>
                    <span className={`profile-tree-count is-${source.allowed}`}>{source.allowed === "all" ? t("profileTree.all-tools") : t("profileTree.counts", { selected: original.tools.filter((tool) => tool.allowed).length, total: original.tools.length })}</span>
                    {rootSupported && <SourceCheckbox label={t("profileTree.at-root", { id: source.target })} value={source.root} disabled={disabled} toggle
                      onChange={(checked) => onSource(source.target, "root", checked)} />}
                  </div>
                  {sourceExpanded && <div className="profile-tree-tools">
                    {source.tools.map((tool) => <div className="profile-tool-row" key={tool.name}>
                      <SourceCheckbox label={t("profileTree.access", { id: `${source.target}/${tool.name}` })} value={tool.allowed ? "all" : "none"} disabled={disabled}
                        onChange={(checked) => onTool(source.target, tool.name, "allowed", checked)} />
                      <code>{tool.name}</code>
                      {rootSupported && <SourceCheckbox label={t("profileTree.at-root", { id: `${source.target}/${tool.name}` })} value={tool.root ? "all" : "none"} disabled={disabled} toggle
                        onChange={(checked) => onTool(source.target, tool.name, "root", checked)} />}
                    </div>)}
                    {!source.tools.length && <p className="profile-tree-empty">{original.tools.length ? t("profileTree.no-tool-matches") : t("profileTree.no-tools")}</p>}
                  </div>}
                </div>;
              })}
              {group.sources.length > limit && <button type="button" className="profile-tree-more"
                onClick={() => setLimits((current) => ({ ...current, [group.id]: limit + 6 }))}>{t("profileTree.more", { count: Math.min(6, group.sources.length - limit) })}</button>}
            </div>}
          </div>;
        })}
      </div>
    </div>
  </section>;
}
