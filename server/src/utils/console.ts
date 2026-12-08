function isPlain(): boolean {
  return !process.stdout.isTTY || process.env.NO_COLOR !== undefined || process.env.TERM === 'dumb';
}

/** 启动时的一小段摘要：项目名 + 角色 + 若干条明细。 */
export function buildStartupSummary(role: string, details: string[] = []): string {
  const plain = isPlain();
  const reset = plain ? '' : '\x1b[0m';
  const dim = plain ? '' : '\x1b[2m';
  const accent = plain ? '' : '\x1b[38;2;34;211;238m';
  const body = details.map((line) => `${dim}  ${line}${reset}`).join('\n');

  return `\n  ${accent}Haven${reset} ${role}\n${body}\n\n`;
}

/** 首次建库且密码为随机生成时打印一次；只写控制台，不写入日志文件。 */
export function buildCredentialCard(username: string, password: string): string {
  const plain = isPlain();
  const reset = plain ? '' : '\x1b[0m';
  const dim = plain ? '' : '\x1b[2m';
  const bold = plain ? '' : '\x1b[1m';
  const accent = plain ? '' : '\x1b[38;2;253;224;71m';
  const rule = `  ${'─'.repeat(48)}`;

  return [
    '',
    `${dim}${rule}${reset}`,
    `${dim}  初始管理员${reset}`,
    `${dim}    username  ${reset}${bold}${username}${reset}`,
    `${dim}    password  ${reset}${accent}${password}${reset}`,
    `${dim}    note      随机生成，仅显示这一次，请妥善保存${reset}`,
    `${dim}${rule}${reset}`,
    '',
  ].join('\n');
}
