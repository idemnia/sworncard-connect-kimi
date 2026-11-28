using System;
using System.Collections.Generic;
using System.IO;
using System.Security.AccessControl;
using System.Security.Principal;
using System.Text;
using System.Web.Script.Serialization;

internal static class KimiSetupTests {
    static readonly JavaScriptSerializer Json = new JavaScriptSerializer();
    static int assertions;

    static void Check(bool condition, string message) {
        assertions++;
        if (!condition) throw new Exception(message);
    }

    static void Fails(Action action, string message) {
        bool failed = false;
        try { action(); } catch (SwornCardKimiSetup.SetupException) { failed = true; }
        Check(failed, message);
    }

    static string Part(char value) { return new string(value, 43); }
    static string Token(char id, char secret) { return "scpat1." + "pc_" + Part(id) + "." + Part(secret); }
    static string Id(char value) { return "pc_" + Part(value); }

    static Dictionary<string, object> Read(string path) {
        return (Dictionary<string, object>)Json.DeserializeObject(File.ReadAllText(path));
    }

    static Dictionary<string, object> Server(Dictionary<string, object> root, string name) {
        return (Dictionary<string, object>)((Dictionary<string, object>)root["mcpServers"])[name];
    }

    static string NewPrivateDirectory() {
        string root = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), "SwornCardKimiTests-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(root);
        var acl = new DirectorySecurity();
        var user = WindowsIdentity.GetCurrent().User;
        acl.SetOwner(user);
        acl.SetAccessRuleProtection(true, false);
        acl.AddAccessRule(new FileSystemAccessRule(user, FileSystemRights.FullControl, InheritanceFlags.ContainerInherit | InheritanceFlags.ObjectInherit, PropagationFlags.None, AccessControlType.Allow));
        Directory.SetAccessControl(root, acl);
        return root;
    }

    static SecurityIdentifier World() { return new SecurityIdentifier(WellKnownSidType.WorldSid, null); }

    static void AddWorldRead(string path, bool directory) {
        FileSystemSecurity acl = directory ? (FileSystemSecurity)Directory.GetAccessControl(path) : File.GetAccessControl(path);
        acl.AddAccessRule(new FileSystemAccessRule(World(), FileSystemRights.ReadAndExecute,
            directory ? InheritanceFlags.ContainerInherit | InheritanceFlags.ObjectInherit : InheritanceFlags.None,
            PropagationFlags.None, AccessControlType.Allow));
        if (directory) Directory.SetAccessControl(path, (DirectorySecurity)acl); else File.SetAccessControl(path, (FileSecurity)acl);
    }

    static void AssertNoWorldRead(string path, string message) {
        foreach (FileSystemAccessRule rule in File.GetAccessControl(path).GetAccessRules(true, true, typeof(SecurityIdentifier)))
            if (rule.AccessControlType == AccessControlType.Allow && rule.IdentityReference.Value == World().Value &&
                (rule.FileSystemRights & FileSystemRights.ReadData) != 0) {
                Check(false, message);
                return;
            }
        Check(true, message);
    }

    static void MergeAndRotate(string path) {
        string oldToken = Token('A', 'B');
        var root = new Dictionary<string, object> {
            { "unrelatedRoot", new Dictionary<string, object> { { "preserve", true } } },
            { "mcpServers", new Dictionary<string, object> {
                { "A manually named connection", new Dictionary<string, object> {
                    { "url", SwornCardKimiSetup.Endpoint },
                    { "headers", new Dictionary<string, object> { { "Authorization", "Bearer " + oldToken }, { "X-Keep", "yes" } } },
                    { "unrelatedServerOption", 17 }
                } },
                { "Other MCP", new Dictionary<string, object> { { "url", "https://example.invalid/mcp" }, { "other", true } } }
            } }
        };
        File.WriteAllText(path, Json.Serialize(root), new UTF8Encoding(false));
        SwornCardKimiSetup.SaveToConfigPath(path, Token('A', 'C'));
        var saved = Read(path);
        Check(((Dictionary<string, object>)saved["unrelatedRoot"])["preserve"].Equals(true), "root fields must survive rotation");
        Check(Server(saved, "Other MCP")["other"].Equals(true), "other servers must survive rotation");
        var rotated = Server(saved, "A manually named connection");
        Check(rotated["unrelatedServerOption"].Equals(17), "server options must survive rotation");
        var headers = (Dictionary<string, object>)rotated["headers"];
        Check(headers["X-Keep"].Equals("yes"), "unrelated headers must survive rotation");
        Check(headers["Authorization"].Equals("Bearer " + Token('A', 'C')), "same full connection id must rotate in place");
        Check(!((Dictionary<string, object>)saved["mcpServers"]).ContainsKey("SwornCard"), "rotation must not add a duplicate default entry");
    }

    static void NewAliasesAndCollisions(string path) {
        File.WriteAllText(path, "{\"mcpServers\":{}}", new UTF8Encoding(false));
        SwornCardKimiSetup.SaveToConfigPath(path, Token('D', 'E'));
        SwornCardKimiSetup.SaveToConfigPath(path, Token('F', 'G'));
        SwornCardKimiSetup.SaveToConfigPath(path, Token('H', 'I'));
        SwornCardKimiSetup.SaveToConfigPath(path, Token('J', 'K'));
        var servers = (Dictionary<string, object>)Read(path)["mcpServers"];
        Check(servers.ContainsKey("SwornCard") && servers.ContainsKey("SwornCard-2") && servers.ContainsKey("SwornCard-3") && servers.ContainsKey("SwornCard-4"), "new entries must use ordered public aliases beyond three connections");
        Check(!servers.ContainsKey("sc_" + Id('D').Substring(Id('D').Length - 34)), "connection identifiers must not become new entry names");
        Check(Server(Read(path), "SwornCard-4") != null, "the first free name after four occupied entries must be used");
    }

    static void RejectsBadInput(string path) {
        File.WriteAllText(path, "{not json", new UTF8Encoding(false));
        string malformed = File.ReadAllText(path);
        Fails(delegate { SwornCardKimiSetup.SaveToConfigPath(path, Token('L', 'M')); }, "malformed JSON must be rejected");
        Check(File.ReadAllText(path).Equals(malformed), "malformed mcp.json must remain unchanged");
        File.WriteAllText(path, "{\"mcpServers\":{}}", new UTF8Encoding(false));
        string valid = File.ReadAllText(path);
        Fails(delegate { SwornCardKimiSetup.SaveToConfigPath(path, "not-a-token"); }, "invalid PAT must be rejected");
        Check(File.ReadAllText(path).Equals(valid), "invalid PAT must not change mcp.json");
    }

    static void MakesNewAndExistingFilesConfidential(string root) {
        string path = Path.Combine(root, "mcp.json");
        File.Delete(path);
        AddWorldRead(root, true); // Simulates a readable but non-writable personal Kimi profile.
        SwornCardKimiSetup.SaveToConfigPath(path, Token('N', 'O'));
        AssertNoWorldRead(path, "new mcp.json must not inherit readable directory ACL");
        AddWorldRead(path, false); // A benign existing 0644-like file is upgraded rather than rejected.
        SwornCardKimiSetup.SaveToConfigPath(path, Token('N', 'P'));
        AssertNoWorldRead(path, "rotation must replace a readable existing mcp.json with a confidential file");
    }

    static void RefusesUnsafeHome() {
        string previous = Environment.GetEnvironmentVariable("KIMI_CODE_HOME");
        try {
            Environment.SetEnvironmentVariable("KIMI_CODE_HOME", Path.GetPathRoot(Path.GetTempPath()));
            Fails(delegate { SwornCardKimiSetup.ConfigPathFromEnvironment(); }, "non-personal KIMI_CODE_HOME must be rejected");
        } finally { Environment.SetEnvironmentVariable("KIMI_CODE_HOME", previous); }
    }

    static int Main() {
        string root = NewPrivateDirectory();
        try {
            string path = Path.Combine(root, "mcp.json");
            MergeAndRotate(path);
            NewAliasesAndCollisions(path);
            RejectsBadInput(path);
            RefusesUnsafeHome();
            MakesNewAndExistingFilesConfidential(root);
            Check(Directory.GetFiles(root, ".sworncard-*.tmp").Length == 0, "atomic temporary files must be cleaned up");
            Console.WriteLine("Windows Kimi setup tests passed: " + assertions + " assertions; synthetic data only.");
            return 0;
        } finally { if (Directory.Exists(root)) Directory.Delete(root, true); }
    }
}
