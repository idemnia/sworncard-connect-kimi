import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import test from 'node:test';

const root = new URL('../', import.meta.url);
const read = (path, encoding) => readFile(new URL(path, root), encoding);

test('first-use instructions pin the same helpers as the Kimi plugin', async () => {
  const manifest = JSON.parse(await read('kimi.plugin.json', 'utf8'));
  const guide = await read('SETUP.md', 'utf8');
  const readme = await read('README.md', 'utf8');
  const skill = await read('skills/sworncard-setup/SKILL.md', 'utf8');
  assert.equal(manifest.skills, './skills/');
  assert.ok(guide.includes('/refs/tags/v' + manifest.version + '.zip'));
  assert.ok(readme.includes('/releases/tag/v' + manifest.version));
  assert.ok(readme.includes('/blob/v' + manifest.version + '/SETUP.md'));
  for (const file of ['setup-macos.rb', 'SwornCardKimiSetup.exe']) {
    const bytes = await read('skills/sworncard-setup/scripts/' + file);
    const sha = createHash('sha256').update(bytes).digest('hex');
    assert.ok(guide.includes('| `' + file + '` | `' + sha + '` |'), 'Checksum mismatch for ' + file);
    assert.ok(skill.includes(file));
  }
  for (const instructions of [guide, readme, skill]) {
    assert.ok(instructions.includes('Проверь подключение и покажи, какие сервисы доступны через SwornCard.'));
  }
});
