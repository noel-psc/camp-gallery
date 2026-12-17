import { globSync, readFileSync, unlinkSync } from 'node:fs';
import { build } from 'esbuild';

// Templates choose entries. Imported components never become standalone scripts.
const entries = new Set();
for (const file of globSync('web/templates/**/*.html')) {
  const html = readFileSync(file, 'utf8');
  for (const [, name] of html.matchAll(/\basset\s+"dist\/([\w-]+)\.js"/g)) entries.add(name);
}
const outdir = 'web/static/dist';
const { metafile } = await build({
  entryPoints: Array.from(entries, name => `./frontend/${name}`),
  bundle: true, splitting: true, format: 'esm', target: 'es2020', jsx: 'automatic',
  minify: true, outdir, metafile: true, logLevel: 'info',
});

// go:embed includes every file under static, including chunks from past builds.
for (const file of globSync(`${outdir}/*.js`)) {
  if (!Object.hasOwn(metafile.outputs, file.replaceAll('\\', '/'))) unlinkSync(file);
}
