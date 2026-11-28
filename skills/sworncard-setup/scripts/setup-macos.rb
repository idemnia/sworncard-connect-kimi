# frozen_string_literal: true

require 'json'
require 'open3'
require 'securerandom'

module SworncardKimiSetup
  ENDPOINT = 'https://connect.sworncard.ru/mcp'
  PAT = /\Ascpat1\.(pc_[A-Za-z0-9_-]{43})\.[A-Za-z0-9_-]{43}\z/

  class SetupError < StandardError; end
  class Cancelled < StandardError; end

  DIALOG = <<~'APPLESCRIPT'
    on run argv
      try
        set promptText to "Вставьте PAT подключения из кабинета Idemnia." & return & return & "Сервер: " & item 1 of argv & return & "Токен будет сохранён только в личном mcp.json Kimi Code на этом Mac."
        set reply to display dialog promptText with title "SwornCard · Kimi Code" default answer "" with hidden answer buttons {"Отмена", "Сохранить"} default button "Сохранить" cancel button "Отмена"
        return text returned of reply
      on error number -128
        return ""
      end try
    end run
  APPLESCRIPT

  module_function

  def connection_id(token)
    match = PAT.match(token.to_s)
    raise SetupError, 'Формат PAT не распознан. Скопируйте весь токен из Idemnia.' unless match
    match[1]
  end

  def config_path(env = ENV, home = Dir.home)
    root = env['KIMI_CODE_HOME']
    root = File.join(home, '.kimi-code') if root.nil? || root.empty?
    raise SetupError, 'Укажите абсолютный личный путь KIMI_CODE_HOME.' unless root.start_with?('/')
    File.join(File.expand_path(root), 'mcp.json')
  end

  def safe_directory!(path)
    current = '/'
    path.split('/').reject(&:empty?).each do |component|
      current = File.join(current, component)
      begin
        info = File.lstat(current)
      rescue Errno::ENOENT
        begin
          Dir.mkdir(current, 0700)
        rescue Errno::EEXIST
          # A concurrent setup may have created it.
        end
        info = File.lstat(current)
      end
      # macOS uses root-owned links such as /var and /tmp.
      if info.symlink? && info.uid == 0 && current != path
        info = File.stat(current)
      end
      trusted_owner = info.uid == Process.uid || (current != path && info.uid == 0)
      writable = (info.mode & 0022) != 0
      sticky_parent = current != path && info.uid == 0 && info.sticky?
      unless info.directory? && trusted_owner && (!writable || sticky_parent)
        raise SetupError, 'Для настройки нужен личный каталог Kimi Code с безопасными правами доступа.'
      end
    end
  end

  def read_config(path)
    return { 'mcpServers' => {} } unless File.exist?(path) || File.symlink?(path)
    info = File.lstat(path)
    unless info.file? && !info.symlink? && info.uid == Process.uid && (info.mode & 0022).zero?
      raise SetupError, 'mcp.json должен быть обычным файлом владельца и не быть доступным на запись другим пользователям.'
    end
    parsed = JSON.parse(File.binread(path))
    raise SetupError, 'mcp.json должен содержать JSON-объект.' unless parsed.is_a?(Hash)
    if parsed.key?('mcpServers') && !parsed['mcpServers'].is_a?(Hash)
      raise SetupError, 'Поле mcpServers в mcp.json должно быть объектом.'
    end
    parsed['mcpServers'] ||= {}
    parsed
  rescue JSON::ParserError
    raise SetupError, 'mcp.json содержит некорректный JSON. Исправьте его перед подключением.'
  end

  def owned_entry?(entry, id)
    return false unless entry.is_a?(Hash) && entry['url'] == ENDPOINT && entry['headers'].is_a?(Hash)
    auth = entry['headers'].select { |key, _value| key.downcase == 'authorization' }
    matches = auth.any? { |_key, value| value.to_s.match?(%r{\ABearer #{Regexp.escape("scpat1.#{id}")}\.[A-Za-z0-9_-]{43}\z}) }
    return false unless matches
    if auth.size != 1 || %w[command args bearerTokenEnvVar].any? { |key| entry.key?(key) } ||
       %w[type transport].any? { |key| entry.key?(key) && entry[key] != 'http' }
      raise SetupError, 'У существующего подключения нестандартная авторизация или транспорт. Обновите его в настройках Kimi Code.'
    end
    true
  end

  def fingerprint(path)
    return nil unless File.exist?(path)
    stat = File.stat(path)
    [stat.dev, stat.ino, stat.size, stat.mtime.to_f]
  end

  def atomic_write(path, data, before)
    directory = File.dirname(path)
    temp = File.join(directory, ".mcp.json.#{Process.pid}.#{SecureRandom.hex(12)}")
    begin
      File.open(temp, File::WRONLY | File::CREAT | File::EXCL, 0600) do |file|
        file.write(JSON.pretty_generate(data))
        file.write("\n")
        file.flush
        file.fsync
      end
      raise SetupError, 'mcp.json был изменён другой программой. Повторите подключение.' unless fingerprint(path) == before
      File.rename(temp, path)
    ensure
      File.delete(temp) if File.exist?(temp)
    end
  end

  def save(token, env: ENV, home: Dir.home)
    id = connection_id(token)
    path = config_path(env, home)
    safe_directory!(File.dirname(path))
    lock_path = "#{path}.lock"
    File.open(lock_path, File::RDWR | File::CREAT | File::NOFOLLOW | File::NONBLOCK, 0600) do |lock|
      info = lock.stat
      unless info.file? && info.uid == Process.uid && info.nlink == 1 && (info.mode & 0077).zero?
        raise SetupError, 'Небезопасный файл блокировки Kimi Code.'
      end
      lock.flock(File::LOCK_EX)
      before = fingerprint(path)
      data = read_config(path)
      matches = data['mcpServers'].select { |_name, entry| owned_entry?(entry, id) }
      if matches.length > 1
        raise SetupError, 'Найдено несколько записей SwornCard для этого PAT. Они сохранены без изменений.'
      end
      name, current = matches.first
      unless name
        index = 1
        loop do
          candidate = index == 1 ? 'SwornCard' : "SwornCard-#{index}"
          unless data['mcpServers'].key?(candidate)
            name = candidate
            break
          end
          index += 1
        end
      end
      entry = current ? current.dup : {}
      entry['url'] = ENDPOINT
      entry['headers'] = (current && current['headers'].is_a?(Hash) ? current['headers'].dup : {})
      auth_key = entry['headers'].keys.find { |key| key.downcase == 'authorization' } || 'Authorization'
      entry['headers'][auth_key] = "Bearer #{token}"
      data['mcpServers'][name] = entry
      atomic_write(path, data, before)
    end
    path
  end

  def ask
    answer, status = Open3.capture2('/usr/bin/osascript', '-e', DIALOG, ENDPOINT, err: File::NULL)
    raise SetupError, 'Не удалось открыть окно ввода PAT.' unless status.success?
    token = answer.chomp
    raise Cancelled if token.empty?
    token
  end

  def run
    raise SetupError, 'Запустите настройку из установленного плагина Kimi Code на macOS.' unless RUBY_PLATFORM.include?('darwin') && ARGV.empty?
    save(ask)
    'Настройка сохранена. Откройте новый чат Kimi Code и отправьте: «Проверь подключение и покажи, какие сервисы доступны через SwornCard.»'
  end
end

if __FILE__ == $PROGRAM_NAME
  begin
    puts SworncardKimiSetup.run
  rescue SworncardKimiSetup::Cancelled
    exit 1
  rescue SworncardKimiSetup::SetupError => error
    warn error.message
    exit 2
  rescue StandardError
    warn 'Не удалось безопасно сохранить настройку Kimi Code.'
    exit 2
  end
end
