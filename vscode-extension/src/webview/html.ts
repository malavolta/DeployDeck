import * as crypto from 'crypto';
import * as vscode from 'vscode';

/**
 * Generates a cryptographic nonce for the webview Content Security Policy.
 */
function getNonce(): string {
  return crypto.randomBytes(16).toString('base64');
}

/**
 * Builds the HTML shell for the DeployDeck webview panel with a strict nonce-based CSP.
 */
export function buildWebviewHtml(webview: vscode.Webview, extensionUri: vscode.Uri): string {
  const stylesUri = webview.asWebviewUri(vscode.Uri.joinPath(extensionUri, 'media', 'styles.css'));
  const scriptUri = webview.asWebviewUri(vscode.Uri.joinPath(extensionUri, 'media', 'main.js'));
  const nonce = getNonce();

  const csp = [
    "default-src 'none'",
    `style-src ${webview.cspSource}`,
    `script-src 'nonce-${nonce}'`,
    `img-src ${webview.cspSource} data:`,
  ].join('; ');

  return `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta http-equiv="Content-Security-Policy" content="${csp}">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <link href="${stylesUri}" rel="stylesheet">
  <title>DeployDeck</title>
</head>
<body>
  <div id="app">
    <div class="empty"><span class="spinner"></span> Checking deploydeck CLI…</div>
  </div>
  <script nonce="${nonce}" src="${scriptUri}"></script>
</body>
</html>`;
}
