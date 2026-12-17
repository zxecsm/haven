import { closeDatabase } from '../src/db/client.js';
import { initDatabase } from '../src/db/index.js';
import { userRepo } from '../src/db/repos/user.repo.js';

const username = process.argv[2]?.trim();

if (!username) {
  console.error('用法：npm run superadmin -- <username>');
  process.exit(1);
}

await initDatabase();

const target = userRepo.findByUsername(username);
if (!target) {
  console.error(`用户不存在：${username}`);
  closeDatabase();
  process.exit(1);
}
if (target.status !== 'active') {
  console.error(`用户已被停用，无法设为超级管理员：${username}`);
  closeDatabase();
  process.exit(1);
}

if (target.is_superadmin === 1) {
  console.log(`${target.username} 已经是超级管理员`);
  closeDatabase();
  process.exit(0);
}

const current = userRepo.findSuperadmin();
if (current) {
  console.error(`已存在超级管理员 ${current.username}，超级管理员不允许转移`);
  closeDatabase();
  process.exit(1);
}

userRepo.setSuperadmin(target.id);

console.log(`已将 ${target.username} 设为超级管理员`);
closeDatabase();
