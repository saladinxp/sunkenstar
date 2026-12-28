// 先编译一份当前的代码。已经编译好的用 SUNKENSTAR_BIN 指过来，就不用再编。
const { execFileSync } = require('node:child_process');
const path = require('node:path');

module.exports = () => {
  if (process.env.SUNKENSTAR_BIN) return;
  const root = path.join(__dirname, '..');
  const bin = path.join(__dirname, '.bin', 'sunkenstar');
  execFileSync('go', ['build', '-o', bin, './cmd/sunkenstar'], {
    cwd: root,
    stdio: 'inherit',
    env: { ...process.env, CGO_ENABLED: '0' },
  });
  process.env.SUNKENSTAR_BIN = bin;
};
