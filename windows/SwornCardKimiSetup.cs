using System;
using System.Collections.Generic;
using System.Drawing;
using System.IO;
using System.Security.AccessControl;
using System.Security.Cryptography;
using System.Security.Principal;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Forms;

[assembly: System.Runtime.Versioning.TargetFramework(".NETFramework,Version=v4.8")]

// This helper deliberately has no command-line configuration surface: a PAT enters only
// through the password control below and is written only to Kimi Code's personal mcp.json.
internal static class SwornCardKimiSetup {
    internal const string Endpoint = "https://connect.sworncard.ru/mcp";
    internal const string Title = "SwornCard · Подключение к Kimi Code";
    static readonly JavaScriptSerializer Json = new JavaScriptSerializer { MaxJsonLength = 1024 * 1024 };
    static readonly Regex Token = new Regex(@"\Ascpat1\.(pc_[A-Za-z0-9_-]{43})\.[A-Za-z0-9_-]{43}\z", RegexOptions.CultureInvariant);
    static readonly HashSet<string> TrustedSids = new HashSet<string>(StringComparer.Ordinal) {
        WindowsIdentity.GetCurrent().User.Value, "S-1-5-18", "S-1-5-32-544", "S-1-3-0", "S-1-3-4"
    };

    internal sealed class SetupException : Exception {
        internal SetupException(string message) : base(message) { }
    }

    static IDictionary<string, object> Map(object value, string error) {
        var map = value as IDictionary<string, object>;
        if (map == null) throw new SetupException(error);
        return map;
    }

    static void EnsurePrivate(FileSystemSecurity security) {
        var owner = security.GetOwner(typeof(SecurityIdentifier)) as SecurityIdentifier;
        if (owner == null || !TrustedSids.Contains(owner.Value))
            throw new SetupException("Файл настройки принадлежит непроверенному пользователю Windows.");
        var descriptor = new RawSecurityDescriptor(security.GetSecurityDescriptorBinaryForm(), 0);
        if (descriptor.DiscretionaryAcl == null)
            throw new SetupException("Не удалось проверить права на личную настройку Kimi Code.");
        const FileSystemRights dangerous = FileSystemRights.WriteData | FileSystemRights.AppendData |
            FileSystemRights.Delete | FileSystemRights.DeleteSubdirectoriesAndFiles |
            FileSystemRights.ChangePermissions | FileSystemRights.TakeOwnership |
            FileSystemRights.WriteAttributes | FileSystemRights.WriteExtendedAttributes;
        foreach (FileSystemAccessRule rule in security.GetAccessRules(true, true, typeof(SecurityIdentifier))) {
            if (rule.AccessControlType == AccessControlType.Allow && !TrustedSids.Contains(rule.IdentityReference.Value) &&
                (rule.FileSystemRights & dangerous) != 0)
                throw new SetupException("Другой пользователь может менять настройки Kimi Code. PAT не сохранён.");
        }
    }

    static void EnsureNotLink(DirectoryInfo directory) {
        if ((directory.Attributes & FileAttributes.ReparsePoint) != 0)
            throw new SetupException("Каталог настройки Kimi Code является файловой ссылкой.");
    }

    static void EnsurePrivateDirectory(string directory, string userProfile) {
        var current = new DirectoryInfo(directory);
        var profile = Path.GetFullPath(userProfile).TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar);
        for (;;) {
            EnsureNotLink(current);
            EnsurePrivate(current.GetAccessControl());
            if (String.Equals(current.FullName.TrimEnd(Path.DirectorySeparatorChar), profile, StringComparison.OrdinalIgnoreCase)) return;
            current = current.Parent;
            if (current == null) throw new SetupException("Нужен личный каталог пользователя Windows.");
        }
    }

    internal static string ConfigPathFromEnvironment() {
        string userProfile = Path.GetFullPath(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile));
        string home = Environment.GetEnvironmentVariable("KIMI_CODE_HOME");
        if (String.IsNullOrWhiteSpace(home)) home = Path.Combine(userProfile, ".kimi-code");
        if (!Path.IsPathRooted(home)) throw new SetupException("KIMI_CODE_HOME должен быть абсолютным личным каталогом.");
        string fullHome = Path.GetFullPath(home);
        if (fullHome.StartsWith(@"\\", StringComparison.Ordinal) ||
            !fullHome.StartsWith(userProfile.TrimEnd(Path.DirectorySeparatorChar) + Path.DirectorySeparatorChar, StringComparison.OrdinalIgnoreCase))
            throw new SetupException("KIMI_CODE_HOME должен находиться в личном профиле Windows.");
        Directory.CreateDirectory(fullHome);
        EnsurePrivateDirectory(fullHome, userProfile);
        return Path.Combine(fullHome, "mcp.json");
    }

    static void EnsurePrivateFile(string path) {
        if ((File.GetAttributes(path) & FileAttributes.ReparsePoint) != 0)
            throw new SetupException("mcp.json является файловой ссылкой.");
        EnsurePrivate(File.GetAccessControl(path));
    }

    static string MutexName(string configPath) {
        using (var sha = SHA256.Create()) {
            byte[] bytes = Encoding.UTF8.GetBytes(configPath.ToUpperInvariant());
            try { return "Local\\SwornCardKimiMcp_" + BitConverter.ToString(sha.ComputeHash(bytes)).Replace("-", ""); }
            finally { Array.Clear(bytes, 0, bytes.Length); }
        }
    }

    static object ReadJson(string path) {
        if (!File.Exists(path)) return new Dictionary<string, object>(StringComparer.Ordinal);
        EnsurePrivateFile(path);
        try {
            string text;
            using (var stream = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.Read))
            using (var reader = new StreamReader(stream, new UTF8Encoding(false), true)) text = reader.ReadToEnd();
            return Json.DeserializeObject(text);
        } catch (SetupException) { throw; }
          catch (Exception) { throw new SetupException("mcp.json Kimi Code повреждён. Он не был изменён."); }
    }

    static bool IsOwnedSlot(IDictionary<string, object> slot, string connectionId) {
        if (slot == null) return false;
        object url;
        if (!slot.TryGetValue("url", out url) || !String.Equals(url as string, Endpoint, StringComparison.Ordinal)) return false;
        object rawHeaders;
        if (!slot.TryGetValue("headers", out rawHeaders)) return false;
        var headers = rawHeaders as IDictionary<string, object>;
        object auth;
        if (headers == null || !headers.TryGetValue("Authorization", out auth)) return false;
        string value = auth as string;
        if (value == null || !value.StartsWith("Bearer ", StringComparison.Ordinal)) return false;
        var match = Token.Match(value.Substring("Bearer ".Length));
        return match.Success && String.Equals(match.Groups[1].Value, connectionId, StringComparison.Ordinal);
    }

    static string NewAlias(IDictionary<string, object> servers) {
        // At most servers.Count() names can be occupied, so this bound always includes a free name.
        for (int ordinal = 1; ordinal <= servers.Count + 1; ordinal++) {
            string candidate = ordinal == 1 ? "SwornCard" : "SwornCard-" + ordinal;
            if (!servers.ContainsKey(candidate)) return candidate;
        }
        throw new SetupException("Не удалось выбрать имя подключения SwornCard.");
    }

    static void Apply(IDictionary<string, object> root, string token) {
        var match = Token.Match(token);
        if (!match.Success) throw new SetupException("Вставьте полный PAT из кабинета Idemnia.");
        string connectionId = match.Groups[1].Value;
        object rawServers;
        if (!root.TryGetValue("mcpServers", out rawServers)) {
            rawServers = new Dictionary<string, object>(StringComparer.Ordinal);
            root["mcpServers"] = rawServers;
        }
        var servers = Map(rawServers, "mcpServers Kimi Code имеет неверную структуру.");
        string alias = null;
        IDictionary<string, object> slot = null;
        foreach (KeyValuePair<string, object> entry in servers) {
            var candidate = entry.Value as IDictionary<string, object>;
            if (!IsOwnedSlot(candidate, connectionId)) continue;
            if (slot != null)
                throw new SetupException("Найдено несколько записей для этого подключения. Они не были изменены.");
            alias = entry.Key;
            slot = candidate;
        }
        if (slot == null) {
            alias = NewAlias(servers);
            slot = new Dictionary<string, object>(StringComparer.Ordinal);
            servers[alias] = slot;
        }
        slot["url"] = Endpoint;
        object rawHeaders;
        IDictionary<string, object> headers;
        if (slot.TryGetValue("headers", out rawHeaders)) headers = Map(rawHeaders, "Заголовки существующего подключения имеют неверную структуру.");
        else { headers = new Dictionary<string, object>(StringComparer.Ordinal); slot["headers"] = headers; }
        headers["Authorization"] = "Bearer " + token;
    }

    static void WriteAtomically(string path, string content) {
        string directory = Path.GetDirectoryName(path);
        byte[] bytes = new UTF8Encoding(false).GetBytes(content);
        string temp = Path.Combine(directory, ".sworncard-" + Guid.NewGuid().ToString("N") + ".tmp");
        try {
            using (var stream = new FileStream(temp, FileMode.CreateNew, FileAccess.Write, FileShare.None, 4096, FileOptions.WriteThrough)) {
                stream.Write(bytes, 0, bytes.Length);
                stream.Flush(true);
            }
            if (File.Exists(path)) File.Replace(temp, path, null, true);
            else File.Move(temp, path);
            EnsurePrivateFile(path);
        } finally {
            Array.Clear(bytes, 0, bytes.Length);
            if (File.Exists(temp)) File.Delete(temp);
        }
    }

    internal static void SaveToConfigPath(string path, string token) {
        if (String.IsNullOrEmpty(path) || Path.GetFileName(path) != "mcp.json") throw new SetupException("Неверный путь настройки Kimi Code.");
        EnsurePrivateDirectory(Path.GetDirectoryName(path), Environment.GetFolderPath(Environment.SpecialFolder.UserProfile));
        var mutex = new Mutex(false, MutexName(path));
        try {
            if (!mutex.WaitOne(TimeSpan.FromSeconds(10))) throw new SetupException("Настройка Kimi Code занята. Повторите попытку.");
            try {
                for (int attempt = 0; ; attempt++) {
                    try {
                        var root = Map(ReadJson(path), "Корень mcp.json Kimi Code должен быть объектом.");
                        Apply(root, token);
                        WriteAtomically(path, Json.Serialize(root));
                        return;
                    } catch (IOException) {
                        if (attempt == 2) throw new SetupException("Kimi Code сейчас использует mcp.json. Закройте его и повторите попытку.");
                        Thread.Sleep(75 * (attempt + 1));
                    }
                }
            } finally { mutex.ReleaseMutex(); }
        } finally { mutex.Dispose(); }
    }

    static void Save(string token) { SaveToConfigPath(ConfigPathFromEnvironment(), token); }

    [STAThread]
    static int Main(string[] args) {
        if (args.Length != 0 || !Environment.UserInteractive) return 2;
        Application.EnableVisualStyles();
        Application.SetCompatibleTextRenderingDefault(false);
        using (var form = new Form {
            Text = Title, StartPosition = FormStartPosition.CenterScreen, FormBorderStyle = FormBorderStyle.FixedDialog,
            MinimizeBox = false, MaximizeBox = false, ClientSize = new Size(500, 244), AutoScaleMode = AutoScaleMode.Font
        }) {
            var prompt = new Label { Text = "Вставьте PAT подключения из кабинета Idemnia.\r\nСервер: " + Endpoint, AutoSize = true, Left = 16, Top = 15 };
            var token = new TextBox { Name = "PersonalAccessToken", AccessibleName = "PAT", UseSystemPasswordChar = true, Left = 16, Top = 64, Width = 468 };
            var status = new Label { Name = "Status", Text = "PAT будет сохранён только в личном mcp.json Kimi Code этого пользователя Windows.", Left = 16, Top = 100, Width = 468, Height = 76 };
            var save = new Button { Name = "Save", Text = "Сохранить", Left = 271, Top = 202, Width = 105 };
            var cancel = new Button { Name = "Cancel", Text = "Отмена", Left = 384, Top = 202, Width = 100, DialogResult = DialogResult.Cancel };
            form.Controls.AddRange(new Control[] { prompt, token, status, save, cancel });
            form.AcceptButton = save; form.CancelButton = cancel;
            int exitCode = 1;
            bool busy = false;
            form.FormClosing += delegate(object sender, FormClosingEventArgs e) { if (busy) e.Cancel = true; };
            save.Click += delegate {
                if (exitCode == 0) { form.Close(); return; }
                busy = true; save.Enabled = cancel.Enabled = token.Enabled = false;
                try {
                    Save(token.Text);
                    exitCode = 0; token.Clear(); token.Visible = cancel.Visible = false;
                    status.Text = "Настройка сохранена. Первый запрос: «Проверь подключение и покажи, какие сервисы доступны через SwornCard.»";
                    save.Text = "Готово";
                } catch (SetupException error) { status.Text = error.Message; }
                  catch (Exception) { status.Text = "Не удалось сохранить личную настройку Kimi Code. Можно повторить попытку."; }
                finally {
                    busy = false; save.Enabled = true;
                    if (exitCode != 0) { cancel.Enabled = token.Enabled = true; token.SelectAll(); token.Focus(); }
                }
            };
            form.Shown += delegate { token.Focus(); };
            form.ShowDialog();
            return exitCode;
        }
    }
}
