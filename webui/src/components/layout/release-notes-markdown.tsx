import { Fragment, type ReactNode } from 'react'

type Block =
  | { type: 'heading'; level: number; text: string }
  | { type: 'code'; code: string }
  | { type: 'list'; items: string[] }
  | { type: 'paragraph'; text: string }

function parseBlocks(markdown: string): Block[] {
  const lines = markdown.replace(/\r\n?/g, '\n').split('\n')
  const blocks: Block[] = []
  let i = 0

  while (i < lines.length) {
    const line = lines[i]
    const trimmed = line.trim()

    if (!trimmed) {
      i += 1
      continue
    }

    if (trimmed.startsWith('```')) {
      const codeLines: string[] = []
      i += 1
      while (i < lines.length && !lines[i].trim().startsWith('```')) {
        codeLines.push(lines[i])
        i += 1
      }
      if (i < lines.length) i += 1
      blocks.push({ type: 'code', code: codeLines.join('\n') })
      continue
    }

    const headingMatch = /^(#{1,3})\s+(.+)$/.exec(trimmed)
    if (headingMatch) {
      blocks.push({
        type: 'heading',
        level: headingMatch[1].length,
        text: headingMatch[2].trim(),
      })
      i += 1
      continue
    }

    if (/^[-*+]\s+/.test(trimmed)) {
      const items: string[] = []
      while (i < lines.length) {
        const listMatch = /^[-*+]\s+(.+)$/.exec(lines[i].trim())
        if (!listMatch) break
        items.push(listMatch[1].trim())
        i += 1
      }
      blocks.push({ type: 'list', items })
      continue
    }

    const paraLines: string[] = []
    while (i < lines.length) {
      const cur = lines[i].trim()
      if (
        !cur ||
        cur.startsWith('```') ||
        /^(#{1,3})\s+/.test(cur) ||
        /^[-*+]\s+/.test(cur)
      ) {
        break
      }
      paraLines.push(cur)
      i += 1
    }
    if (paraLines.length > 0) {
      blocks.push({ type: 'paragraph', text: paraLines.join(' ') })
    }
  }

  return blocks
}

function isSafeHttpUrl(url: string): boolean {
  try {
    const parsed = new URL(url)
    return parsed.protocol === 'http:' || parsed.protocol === 'https:'
  } catch {
    return false
  }
}

const INLINE_TOKEN_RE =
  /(`[^`]+`|\*\*[^*]+\*\*|\[[^\]]+\]\((https?:\/\/[^\s)]+)\)|https?:\/\/[^\s<>()]+)/g

function renderInline(text: string): ReactNode[] {
  const out: ReactNode[] = []
  let lastIndex = 0
  let key = 0

  for (const match of text.matchAll(INLINE_TOKEN_RE)) {
    const idx = match.index ?? 0
    if (idx > lastIndex) {
      out.push(text.slice(lastIndex, idx))
    }

    const token = match[0]
    if (token.startsWith('`') && token.endsWith('`')) {
      out.push(
        <code
          key={key++}
          className='rounded bg-muted px-1 py-0.5 font-mono text-[11px]'
        >
          {token.slice(1, -1)}
        </code>
      )
    } else if (token.startsWith('**') && token.endsWith('**')) {
      out.push(
        <strong key={key++} className='font-semibold text-foreground'>
          {token.slice(2, -2)}
        </strong>
      )
    } else if (token.startsWith('[')) {
      const linkMatch = /^\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)$/.exec(token)
      if (linkMatch && isSafeHttpUrl(linkMatch[2])) {
        out.push(
          <a
            key={key++}
            href={linkMatch[2]}
            target='_blank'
            rel='noreferrer'
            className='text-primary underline-offset-2 hover:underline'
          >
            {linkMatch[1]}
          </a>
        )
      } else {
        out.push(token)
      }
    } else if (isSafeHttpUrl(token)) {
      const cleaned = token.replace(/[.,;:!?]+$/, '')
      const suffix = token.slice(cleaned.length)
      out.push(
        <Fragment key={key++}>
          <a
            href={cleaned}
            target='_blank'
            rel='noreferrer'
            className='break-all text-primary underline-offset-2 hover:underline'
          >
            {cleaned}
          </a>
          {suffix}
        </Fragment>
      )
    } else {
      out.push(token)
    }

    lastIndex = idx + token.length
  }

  if (lastIndex < text.length) {
    out.push(text.slice(lastIndex))
  }

  return out
}

export function ReleaseNotesMarkdown({ content }: { content: string }) {
  const blocks = parseBlocks(content)

  return (
    <div className='space-y-2.5 text-xs leading-relaxed text-foreground/90'>
      {blocks.map((block, idx) => {
        switch (block.type) {
          case 'heading':
            return (
              <h4
                key={idx}
                className={
                  block.level <= 2
                    ? 'font-semibold text-foreground'
                    : 'font-medium text-foreground'
                }
              >
                {renderInline(block.text)}
              </h4>
            )
          case 'code':
            return (
              <pre
                key={idx}
                className='overflow-x-auto rounded border bg-background/80 p-2 font-mono text-[11px] leading-snug'
              >
                <code>{block.code}</code>
              </pre>
            )
          case 'list':
            return (
              <ul key={idx} className='list-disc space-y-1 pl-4'>
                {block.items.map((item, itemIdx) => (
                  <li key={itemIdx} className='break-words'>
                    {renderInline(item)}
                  </li>
                ))}
              </ul>
            )
          case 'paragraph':
            return (
              <p key={idx} className='break-words'>
                {renderInline(block.text)}
              </p>
            )
        }
      })}
    </div>
  )
}
