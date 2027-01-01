import { execFileSync } from "node:child_process";
import console from "node:console";
import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import process from "node:process";
import ts from "typescript";

const admin = "admin-ui";
const dictionaries = "go-hub/internal/hub/panelcopy";
const exceptions = `${admin}/i18n-legacy.txt`;
const adoptionBase = "d851f5f952e54ac4e66d307d777685cda0a36817";
const source = `${admin}/src`;
const sourceFile = /\.[cm]?[jt]sx?$/;
const testFile = /(?:\.test\.|\.spec\.|\/test\/|\.d\.)/;
const copyAttributes = new Set(["alt", "aria-description", "aria-label", "aria-roledescription", "aria-valuetext", "placeholder", "title"]);
const copyProperties = new Set(["description", "grants", "hint", "label", "message", "placeholder", "summary", "title"]);
const neutral = /^(?:B|G|BezHands|CloudOS|ChatGPT|Claude|Claude Code|Codex|OpenCode|OAuth2?|MCP|SSE|URL|PID|HTTP|HTTPS|JSON|Bearer|CPU|RAM|SDK|API|ID|CLI|OAuth 2\.0|[?+×·—–.,:;()!|/<>≥%=\s\d-]+)$/u;

function allFiles(dir) {
  return readdirSync(dir, { withFileTypes: true })
    .flatMap((item) => item.isDirectory() ? allFiles(join(dir, item.name)) : [join(dir, item.name)]);
}

function gitShow(ref, path) {
  return execFileSync("git", ["show", `${ref}:${path}`], { encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] });
}

function pathsFrom(text) {
  return new Set(text.split(/\r?\n/u).map((line) => line.trim()).filter((line) => line && !line.startsWith("#")));
}

function isCopyAttribute(name) {
  return copyAttributes.has(name) || /^(?:help|empty|copy|error)(?:Text|Message|Label)$/u.test(name);
}

function flowsToCopy(node) {
  const parent = node.parent;
  if (!parent) return false;
  if (ts.isJsxAttribute(parent)) return isCopyAttribute(parent.name.getText());
  if (ts.isPropertyAssignment(parent)) return copyProperties.has(parent.name.getText());
  if (ts.isJsxExpression(parent)) return !ts.isJsxAttribute(parent.parent) || flowsToCopy(parent);
  if (ts.isParenthesizedExpression(parent)) return flowsToCopy(parent);
  if (ts.isConditionalExpression(parent)) return parent.condition !== node && flowsToCopy(parent);
  if (ts.isBinaryExpression(parent)) {
    return [ts.SyntaxKind.PlusToken, ts.SyntaxKind.BarBarToken, ts.SyntaxKind.QuestionQuestionToken, ts.SyntaxKind.AmpersandAmpersandToken]
      .includes(parent.operatorToken.kind) && flowsToCopy(parent);
  }
  return false;
}

function enclosingAttribute(node) {
  for (let parent = node.parent; parent; parent = parent.parent) {
    if (ts.isJsxAttribute(parent)) return parent.name.getText();
    if (ts.isJsxElement(parent) || ts.isJsxSelfClosingElement(parent) || ts.isJsxFragment(parent)) break;
  }
  return "";
}

function technicalCopy(literal, attribute) {
  // A path example and labels around interpolated protocol data are not prose.
  if (attribute === "placeholder" && /^\/(?:[A-Za-z0-9._-]+\/)*[A-Za-z0-9._-]+$/u.test(literal)) return true;
  return /^(?:· )?(?:MCP: |PID |v)(?:\{\}| · |\s)+$/u.test(literal);
}

function visibleLiterals(file, code) {
  const tree = ts.createSourceFile(file, code, ts.ScriptTarget.Latest, true);
  const items = [];
  function visit(node) {
    let literal;
    if (ts.isJsxText(node) || ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) literal = node.text;
    if (ts.isTemplateExpression(node)) literal = node.head.text + node.templateSpans.map(({ literal }) => "{}" + literal.text).join("");
    if (literal !== undefined) {
      literal = literal.replace(/\s+/gu, " ").trim();
      const attribute = enclosingAttribute(node);
      const technicalAttribute = attribute && !isCopyAttribute(attribute);
      if (ts.isStringLiteral(node) && ts.isPropertyAssignment(node.parent) && node.parent.name === node) return;
      const cyrillic = /\p{Script=Cyrillic}/u.test(literal);
      const englishProse = /\b[A-Za-z]{2,}\s+[A-Za-z]{2,}\b/u.test(literal);
      const visibleSlot = (ts.isJsxText(node) || flowsToCopy(node)) && /[A-Za-z]/u.test(literal);
      if (literal && !neutral.test(literal) &&
          (cyrillic || !technicalAttribute && !technicalCopy(literal, attribute) && (englishProse || visibleSlot))) {
        const { line } = tree.getLineAndCharacterOfPosition(node.getStart(tree));
        items.push({ literal, line: line + 1 });
      }
    }
    ts.forEachChild(node, visit);
  }
  visit(tree);
  return items;
}

function counts(items) {
  const result = new Map();
  for (const { literal } of items) result.set(literal, (result.get(literal) ?? 0) + 1);
  return result;
}

function placeholders(value) {
  return [...new Set(value.match(/\{\w+\}/gu) ?? [])].sort().join(" ");
}

function translationIssues(en, ru) {
  const issues = [];
  // Go shares these dictionaries, but the TypeScript compiler cannot check its keys.
  const loginKeys = ["admin_login_page.go", "server.go"].flatMap((file) =>
    [...readFileSync(join(dictionaries, "..", file), "utf8").matchAll(/"(login\.[\w.-]+)"/gu)].map(([, key]) => key));
  for (const key of new Set([...Object.keys(en), ...Object.keys(ru), ...loginKeys])) {
    if (typeof en[key] !== "string" || !en[key].trim()) issues.push(`Missing en translation for ${key}`);
    if (typeof ru[key] !== "string" || !ru[key].trim()) issues.push(`Missing ru translation for ${key}`);
    if (typeof ru[key] === "string" && typeof en[key] === "string" && placeholders(en[key]) !== placeholders(ru[key])) {
      issues.push(`Different interpolation fields for ${key}`);
    }
  }
  return issues;
}

function inventory() {
  const files = allFiles(source).filter((file) => sourceFile.test(file) && !testFile.test(file)).sort();
  return new Map(files.map((file) => [file, visibleLiterals(file, readFileSync(file, "utf8"))]));
}

function review(base, found) {
  const current = pathsFrom(readFileSync(exceptions, "utf8"));
  const atBase = base === adoptionBase ? null : pathsFrom(gitShow(base, exceptions));
  const issues = [];
  for (const file of current) {
    if (atBase && !atBase.has(file)) issues.push(`Legacy exceptions cannot grow: ${file}`);
    if (!found.get(file)?.length) issues.push(`Remove obsolete language exception: ${file}`);
  }
  for (const [file, literals] of found) {
    if (!literals.length) continue;
    const allowance = current.has(file) ? counts(visibleLiterals(file, gitShow(base, file))) : new Map();
    for (const { literal, line } of literals) {
      const remaining = allowance.get(literal) ?? 0;
      if (remaining === 0) issues.push(`${file}:${line}: Move visible text to the panel dictionaries: ${JSON.stringify(literal)}`);
      else allowance.set(literal, remaining - 1);
    }
  }
  return issues;
}

function reviewBase(candidate) {
  if (!candidate || /^0{40}$/u.test(candidate) || candidate === adoptionBase) return adoptionBase;
  // The first branch and pre-adoption release heads have no ratchet file yet.
  // Never substitute a base for a missing object or a broken checkout.
  const previous = execFileSync("git", ["ls-tree", candidate, "--", exceptions], { encoding: "utf8" });
  if (previous.trim()) return candidate;
  const history = execFileSync("git", ["log", "-1", "--format=%H", candidate, "--", exceptions], { encoding: "utf8" });
  if (history.trim()) throw new Error("Missing panel language ratchet at the comparison revision");
  return adoptionBase;
}

const found = inventory();
if (process.argv[2] === "--inventory") {
  for (const [file, items] of found) if (items.length) console.log(file);
} else {
  const read = (lang) => JSON.parse(readFileSync(`${dictionaries}/${lang}.json`, "utf8"));
  const en = read("en"), ru = read("ru");
  const issues = [...translationIssues(en, ru), ...review(reviewBase(process.argv[2]), found)];
  if (issues.length) {
    for (const issue of issues) console.error(issue);
    process.exitCode = 1;
  } else console.log(`Panel language: ${Object.keys(en).length} bilingual keys; no new inline copy.`);
}
