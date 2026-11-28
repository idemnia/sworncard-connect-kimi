# frozen_string_literal: true

require 'tmpdir'
require 'securerandom'
require 'json'
require 'fileutils'
require_relative '../skills/sworncard-setup/scripts/setup-macos'

def check(value, message)
  raise message unless value
end

def refuses
  yield
  raise 'unexpected success'
rescue SworncardKimiSetup::SetupError
end

Dir.mktmpdir('sworncard-kimi-macos-') do |root|
  home = File.join(root, 'home')
  FileUtils.mkdir_p(home, mode: 0700)
  env = { 'KIMI_CODE_HOME' => File.join(home, 'kimi') }
  id = 'pc_' + SecureRandom.urlsafe_base64(32)
  first = "scpat1.#{id}.#{SecureRandom.urlsafe_base64(32)}"
  second = "scpat1.#{id}.#{SecureRandom.urlsafe_base64(32)}"
  check(SworncardKimiSetup.server_name(first) == "sc_#{id[-34, 34]}", 'alias is not deterministic')
  refuses { SworncardKimiSetup.save('not-a-pat', env: env, home: home) }
  path = SworncardKimiSetup.save(first, env: env, home: home)
  data = JSON.parse(File.read(path))
  alias_name = SworncardKimiSetup.server_name(first)
  check(data['mcpServers'][alias_name]['headers']['Authorization'] == "Bearer #{first}", 'first PAT missing')
  data['mcpServers']['other'] = { 'url' => 'https://example.invalid/mcp' }
  data['mcpServers'][alias_name]['user_note'] = 'keep this setting'
  legacy_name = "sc_#{id[-34, 34]}"
  data['mcpServers'][legacy_name] = data['mcpServers'].delete(alias_name)
  File.write(path, JSON.pretty_generate(data)); File.chmod(0644, path)
  SworncardKimiSetup.save(second, env: env, home: home)
  saved = JSON.parse(File.read(path))
  check(saved['mcpServers']['other']['url'] == 'https://example.invalid/mcp', 'other MCP entry lost')
  check(saved['mcpServers'][legacy_name]['user_note'] == 'keep this setting', 'user server setting lost')
  check(saved['mcpServers'][legacy_name]['headers']['Authorization'] == "Bearer #{second}", 'rotation did not preserve legacy entry name')
  check(!File.read(path).include?(first), 'old PAT remained after rotation')
  check((File.stat(path).mode & 0077).zero?, 'atomic replacement did not make secret file private')
  File.write(path, '{bad'); File.chmod(0600, path)
  refuses { SworncardKimiSetup.save(second, env: env, home: home) }
  File.write(path, JSON.generate('mcpServers' => { 'SwornCard' => { 'url' => 'https://foreign.invalid/mcp' } })); File.chmod(0600, path)
  SworncardKimiSetup.save(second, env: env, home: home)
  check(JSON.parse(File.read(path))['mcpServers'].key?('SwornCard-2'), 'foreign SwornCard was not preserved with numbered new entry')
  File.delete(path); File.symlink(File.join(home, 'foreign.json'), path)
  refuses { SworncardKimiSetup.save(second, env: env, home: home) }
  File.delete(path)
  third_id = 'pc_' + SecureRandom.urlsafe_base64(32)
  third = "scpat1.#{third_id}.#{SecureRandom.urlsafe_base64(32)}"
  pids = [second, third].map do |token|
    fork { SworncardKimiSetup.save(token, env: env, home: home); exit! 0 }
  end
  pids.each { |pid| check(Process.wait2(pid)[1].success?, 'concurrent helper save failed') }
  concurrent = JSON.parse(File.read(path))['mcpServers']
  check(concurrent.key?('SwornCard') && concurrent.key?('SwornCard-2'), 'concurrent additions lost an entry')
  puts 'PASS: validation, deterministic alias, rotation, preservation, invalid JSON, foreign alias, symlink refusal'
end
