import { Fragment } from 'react';
import { httpsLink } from './contract';

// No HTML, images, remote embeds, application commands or recursive markup.
const inline = (line: string) =>
  line.split(/(\[[^\]\n]+\]\([^\s)]+\)|\*\*[^*\n]+\*\*|\*[^*\n]+\*)/gu).map((part, i) => {
    const link = /^\[([^\]]+)\]\(([^\s)]+)\)$/u.exec(part);
    if (link && httpsLink(link[2]))
      return (
        <a key={i} href={link[2]} rel="noopener noreferrer" target="_blank">
          {link[1]}
        </a>
      );
    if (part.length > 4 && part.startsWith('**') && part.endsWith('**'))
      return <strong key={i}>{part.slice(2, -2)}</strong>;
    if (part.length > 2 && part.startsWith('*') && part.endsWith('*'))
      return <em key={i}>{part.slice(1, -1)}</em>;
    return <Fragment key={i}>{part}</Fragment>;
  });

export const WorkspaceCopy = ({ description }: { description: string }) => {
  const lines = description.split(/\r?\n/);
  const parts = [];
  for (let index = 0; index < lines.length;) {
    const start = index;
    if (/^[-*] /.test(lines[index])) {
      const items = [];
      while (index < lines.length && /^[-*] /.test(lines[index])) {
        items.push(<li key={index}>{inline(lines[index].slice(2))}</li>);
        index++;
      }
      parts.push(<ul key={start}>{items}</ul>);
    } else {
      parts.push(<div key={index}>{inline(lines[index])}</div>);
      index++;
    }
  }
  return <>{parts}</>;
};
