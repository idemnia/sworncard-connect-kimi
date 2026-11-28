# frozen_string_literal: true

require 'tmpdir'
require_relative '../skills/sworncard-setup/scripts/setup-macos'

abort 'macOS required' unless RUBY_PLATFORM.include?('darwin')
Dir.mktmpdir('sworncard-kimi-dialog-') do |root|
  output = File.join(root, 'dialog.scpt')
  abort 'dialog does not compile' unless system('/usr/bin/osacompile', '-o', output, '-e', SworncardKimiSetup::DIALOG)
end
# The runner dismisses the real dialog via AppleScript's timeout. No accessibility
# permission or test backdoor in the distributed helper is needed.
dialog = SworncardKimiSetup::DIALOG.sub('with hidden answer', 'with hidden answer giving up after 2')
dialog = dialog.sub('return text returned of reply', 'return gave up of reply')
result, status = Open3.capture2('/usr/bin/osascript', '-e', dialog, SworncardKimiSetup::ENDPOINT)
abort 'native dialog did not open and time out' unless status.success? && result.strip == 'true'
puts 'PASS: native masked dialog displayed and timed out'
