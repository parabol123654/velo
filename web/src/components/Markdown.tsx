import React, { useRef, useState } from 'react';
import { ImagePlus, Eye, Edit3 } from 'lucide-react';
import { api } from '../api';

const LOCAL = 'http://velo.invalid';

function isSameOrigin(url: string): boolean {
  try {
    return new URL(url, LOCAL).origin === LOCAL;
  } catch {
    return false;
  }
}

function renderInline(text: string): React.ReactNode[] {
  // Tokenize inline images ![alt](url), links [text](url), inline code `code`, bold **text**
  const pattern = /(!\[[^\]]*\]\([^)]+\)|\[[^\]]+\]\([^)]+\)|`[^`]+`|\*\*[^*]+\*\*)/g;
  const parts = text.split(pattern);
  return parts.map((part, idx) => {
    if (!part) return null;
    if (part.startsWith('![') && part.includes('](') && part.endsWith(')')) {
      const sep = part.indexOf('](');
      const alt = part.slice(2, sep);
      const url = part.slice(sep + 2, -1);
      // Only Velo's own paths display: a remote image would tell its host
      // who viewed it (the CSP blocks it too). Judge by the parsed URL, as the
      // browser does: `//host`, `/\host` and `/<tab>/host` are all remote.
      if (url.startsWith('/') && isSameOrigin(url)) {
        return (
          <a key={idx} href={url} target="_blank" rel="noreferrer" className="block my-2">
            <img
              src={url}
              alt={alt}
              className="max-h-72 rounded-lg object-contain bg-raised"
            />
          </a>
        );
      }
      if (url.startsWith('/') || url.startsWith('http://') || url.startsWith('https://')) {
        return (
          <a
            key={idx}
            href={url}
            target="_blank"
            rel="noreferrer"
            className="text-fg underline underline-offset-2 hover:text-strong"
          >
            {alt || url}
          </a>
        );
      }
    }
    if (part.startsWith('[') && part.includes('](') && part.endsWith(')')) {
      const sep = part.indexOf('](');
      const label = part.slice(1, sep);
      const url = part.slice(sep + 2, -1);
      if (url.startsWith('/') || url.startsWith('http://') || url.startsWith('https://')) {
        return (
          <a
            key={idx}
            href={url}
            target="_blank"
            rel="noreferrer"
            className="text-fg underline underline-offset-2 hover:text-strong"
          >
            {label}
          </a>
        );
      }
    }
    if (part.startsWith('`') && part.endsWith('`') && part.length >= 2) {
      return (
        <code
          key={idx}
          className="px-1 rounded bg-raised text-[13px] text-fg"
        >
          {part.slice(1, -1)}
        </code>
      );
    }
    if (part.startsWith('**') && part.endsWith('**') && part.length >= 4) {
      return (
        <strong key={idx} className="font-medium text-strong">
          {part.slice(2, -2)}
        </strong>
      );
    }
    return <React.Fragment key={idx}>{part}</React.Fragment>;
  });
}

// toggleChecklistLine flips the `- [ ]` / `- [x]` marker on one line of Markdown.
export function toggleChecklistLine(content: string, lineIdx: number, currentlyChecked: boolean): string {
  const lines = content.split('\n');
  lines[lineIdx] = lines[lineIdx].replace(
    currentlyChecked ? /^(\s*[-*]\s+)\[[xX]\]/ : /^(\s*[-*]\s+)\[ \]/,
    currentlyChecked ? '$1[ ]' : '$1[x]'
  );
  return lines.join('\n');
}

// ChecklistTarget is the body of POST /api/issues/{ref}/checklist for one task
// line: its 1-based index, and the text the server must still find there (so
// a description changed meanwhile gives an error, never another item ticked).
export type ChecklistTarget = { index: number; expect: string; checked: boolean };

// serverTaskRe is the server's task line (internal/db/checklist.go):
// [\t\f\r ] is Go's \s, which unlike JavaScript's does not match Unicode
// spaces, and [^\n] is Go's ., which unlike JavaScript's matches \r.
const serverTaskRe = /^[\t\f\r ]*[-*][\t\f\r ]+\[([ xX])\]([^\n]*)$/;

// goTrimSpace trims what Go's strings.TrimSpace trims (unicode.IsSpace): unlike
// String.prototype.trim it keeps U+FEFF and removes U+0085, so expect matches
// the server's item text.
const goSpace = '\\t\\n\\v\\f\\r \\u0085\\u00a0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000';
const goTrimRe = new RegExp(`^[${goSpace}]+|[${goSpace}]+$`, 'g');
export const goTrimSpace = (s: string) => s.replace(goTrimRe, '');

// checklistTarget names the task on lineIdx, counting task lines outside code
// fences as the server does.
export function checklistTarget(content: string, lineIdx: number, currentlyChecked: boolean): ChecklistTarget {
  let index = 0;
  let count = 0;
  let expect = '';
  let inFence = false;
  content.split('\n').forEach((ln, i) => {
    if (goTrimSpace(ln).startsWith('```')) {
      inFence = !inFence;
      return;
    }
    const m = inFence ? null : ln.match(serverTaskRe);
    if (!m) return;
    count++;
    if (i === lineIdx) [index, expect] = [count, goTrimSpace(m[2])];
  });
  return { index, expect, checked: !currentlyChecked };
}

export function MarkdownView({
  content,
  onToggleChecklist,
}: {
  content: string;
  // nextContent is the whole text with the line flipped; target names the task for the server.
  onToggleChecklist?: (nextContent: string, target: ChecklistTarget) => void;
}) {
  if (!content.trim()) {
    return <p className="t-body text-muted">No description provided.</p>;
  }

  const lines = content.split('\n');
  const blocks: React.ReactNode[] = [];
  let i = 0;

  const toggleLine = (lineIdx: number, currentlyChecked: boolean) => {
    onToggleChecklist?.(
      toggleChecklistLine(content, lineIdx, currentlyChecked),
      checklistTarget(content, lineIdx, currentlyChecked)
    );
  };

  while (i < lines.length) {
    const line = lines[i];

    if (goTrimSpace(line).startsWith('```')) { // fences found as the server finds them
      const codeLines: string[] = [];
      i++;
      while (i < lines.length && !goTrimSpace(lines[i]).startsWith('```')) {
        codeLines.push(lines[i]);
        i++;
      }
      i++; // skip closing fence
      blocks.push(
        <pre
          key={`code-${i}`}
          className="my-2 p-3 rounded-lg bg-raised text-fg overflow-x-auto t-table whitespace-pre"
        >
          <code>{codeLines.join('\n')}</code>
        </pre>
      );
      continue;
    }

    if (!line.trim()) {
      i++;
      continue;
    }

    if (line.startsWith('### ')) {
      blocks.push(
        <h3 key={i} className="text-[14px] leading-[22px] font-medium text-strong mt-4 mb-1">
          {renderInline(line.slice(4))}
        </h3>
      );
      i++;
      continue;
    }
    if (line.startsWith('## ')) {
      blocks.push(
        <h2 key={i} className="text-[16px] leading-[24px] font-medium text-strong mt-4 mb-1">
          {renderInline(line.slice(3))}
        </h2>
      );
      i++;
      continue;
    }
    if (line.startsWith('# ')) {
      blocks.push(
        <h1 key={i} className="t-section mt-4 mb-1">
          {renderInline(line.slice(2))}
        </h1>
      );
      i++;
      continue;
    }

    if (line.startsWith('> ')) {
      blocks.push(
        <blockquote
          key={i}
          className="border-l border-line pl-3 my-2 t-body text-muted"
        >
          {renderInline(line.slice(2))}
        </blockquote>
      );
      i++;
      continue;
    }

    // A checkbox only for a line the server counts as a task (see serverTaskRe).
    const taskMatch = line.match(serverTaskRe);
    // Text is required too: with none, expect could not guard the index.
    if (taskMatch && /^[\t\f\r ]/.test(taskMatch[2]) && taskMatch[2].trim() !== '') {
      const checked = taskMatch[1].toLowerCase() === 'x';
      const lineIdx = i;
      blocks.push(
        <label
          key={i}
          className="flex items-start gap-2 py-0.5 t-body cursor-pointer select-none"
        >
          <input
            type="checkbox"
            checked={checked}
            disabled={!onToggleChecklist}
            onChange={() => toggleLine(lineIdx, checked)}
            className="mt-1 rounded accent-strong grayscale cursor-pointer"
          />
          <span className={checked ? 'line-through text-dim' : 'text-fg'}>
            {renderInline(taskMatch[2].trim())}
          </span>
        </label>
      );
      i++;
      continue;
    }

    const bulletMatch = line.match(/^\s*[-*]\s+(.*)$/);
    if (bulletMatch) {
      blocks.push(
        <div key={i} className="flex items-start gap-2 py-0.5 t-body text-fg">
          <span className="text-muted" aria-hidden="true">•</span>
          <div>{renderInline(bulletMatch[1])}</div>
        </div>
      );
      i++;
      continue;
    }

    blocks.push(
      <p key={i} className="t-body text-fg my-1">
        {renderInline(line)}
      </p>
    );
    i++;
  }

  return <div className="space-y-0.5">{blocks}</div>;
}

export function MarkdownEditor({
  value,
  onChange,
  placeholder = 'Write Markdown... (Ctrl+V to paste screenshots, - [ ] for task lists)',
  rows = 5,
  issueId,
  onSubmitShortcut,
}: {
  value: string;
  onChange: (next: string) => void;
  placeholder?: string;
  rows?: number;
  issueId?: string;
  onSubmitShortcut?: () => void;
}) {
  const [tab, setTab] = useState<'write' | 'preview'>('write');
  const [uploading, setUploading] = useState(false);
  const taRef = useRef<HTMLTextAreaElement>(null);
  const fileRef = useRef<HTMLInputElement>(null);

  const insertAtCursor = (snippet: string) => {
    const el = taRef.current;
    if (!el) {
      onChange(value + (value ? '\n' : '') + snippet);
      return;
    }
    const start = el.selectionStart ?? value.length;
    const end = el.selectionEnd ?? value.length;
    const next = value.slice(0, start) + snippet + value.slice(end);
    onChange(next);
  };

  const handleUploadFile = async (file: File) => {
    setUploading(true);
    try {
      const res = await api.uploadAttachment(file, issueId);
      insertAtCursor(res.markdown + '\n');
    } catch (err) {
      alert(err instanceof Error ? err.message : 'Upload failed');
    } finally {
      setUploading(false);
    }
  };

  const handlePaste = async (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const items = e.clipboardData?.items;
    if (!items) return;
    for (const item of Array.from(items)) {
      if (item.kind === 'file') {
        const f = item.getAsFile();
        if (f) {
          e.preventDefault();
          await handleUploadFile(f);
          return;
        }
      }
    }
  };

  return (
    <div className="rounded bg-raised border border-line-strong overflow-hidden">
      <div className="flex items-center justify-between px-2 py-1 border-b border-line t-meta">
        <div className="flex items-center gap-1">
          <button
            type="button"
            onClick={() => setTab('write')}
            aria-pressed={tab === 'write'}
            className={`flex items-center gap-1 px-2 py-1 rounded ${
              tab === 'write' ? 'bg-surface text-fg' : 'text-muted hover:text-fg'
            }`}
          >
            <Edit3 className="w-3 h-3" /> Write
          </button>
          <button
            type="button"
            onClick={() => setTab('preview')}
            aria-pressed={tab === 'preview'}
            className={`flex items-center gap-1 px-2 py-1 rounded ${
              tab === 'preview' ? 'bg-surface text-fg' : 'text-muted hover:text-fg'
            }`}
          >
            <Eye className="w-3 h-3" /> Preview
          </button>
        </div>

        <div className="flex items-center gap-2">
          <input
            ref={fileRef}
            type="file"
            accept="image/*,.log,.txt,.json,.pdf"
            className="hidden"
            onChange={(e) => {
              const f = e.target.files?.[0];
              if (f) void handleUploadFile(f);
              e.target.value = '';
            }}
          />
          <button
            type="button"
            onClick={() => fileRef.current?.click()}
            disabled={uploading}
            className="flex items-center gap-1 px-2 py-1 rounded text-muted hover:text-fg"
          >
            <ImagePlus className="w-3.5 h-3.5" />
            <span>{uploading ? 'Uploading...' : 'Attach or paste image'}</span>
          </button>
        </div>
      </div>

      {tab === 'write' ? (
        <textarea
          ref={taRef}
          rows={rows}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          onPaste={handlePaste}
          onKeyDown={(e) => {
            if ((e.metaKey || e.ctrlKey) && e.key === 'Enter' && onSubmitShortcut) {
              e.preventDefault();
              onSubmitShortcut();
            }
          }}
          placeholder={placeholder}
          className="block w-full p-3 t-body bg-transparent text-fg placeholder:text-muted resize-y"
        />
      ) : (
        <div className="p-3 min-h-[100px]">
          <MarkdownView content={value} onToggleChecklist={onChange} />
        </div>
      )}
    </div>
  );
}
