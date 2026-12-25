// build-pev2.mjs bundles vue and pev2 for the Plan page into ../internal/web/dist/pev2, with ONE change to pev2's
// published code: its error view ("Couldn't parse plan") sets the plan's source as the code element's text, where
// pev2 1.25.0 sets it as HTML (so a plan that holds markup was drawn as markup). The build fails unless that site is
// found exactly once in pev2's dist, so a pev2 version that moves or adds it stops the build until it is read.
import { build } from 'esbuild';
import { copyFile, readFile, rm } from 'node:fs/promises';

const out = '../internal/web/dist/pev2';

// the error view's code element: its props object, then Vue's patch flag and its dynamic props list
const site = /\{\s*innerHTML:\s*([\w$]+)\.planSource\s*\}(\s*,\s*null\s*,\s*\d+\s*,\s*)[\w$]+\)/g;

let patched = 0;
const errorViewAsText = {
  name: 'pev2-error-view-as-text',
  setup(b) {
    b.onLoad({ filter: /[\\/]node_modules[\\/]pev2[\\/]dist[\\/]pev2\.es\.js$/ }, async (args) => {
      const src = await readFile(args.path, 'utf8');
      const n = [...src.matchAll(site)].length;
      if (n !== 1) {
        throw new Error(`pev2's error view: ${n} sites in ${args.path}, want exactly 1 - read the new version before it ships`);
      }
      patched++;
      return { contents: src.replace(site, '{ textContent: $1.planSource }$2["textContent"])'), loader: 'js' };
    });
  },
};

await rm(out, { recursive: true, force: true });
await build({
  entryPoints: [{ in: 'vue', out: 'vue' }, { in: 'pev2', out: 'pev2' }],
  bundle: true,
  splitting: true,
  minify: true,
  format: 'esm',
  target: 'es2020',
  outdir: out,
  chunkNames: 'chunk-[hash]',
  define: {
    'process.env.NODE_ENV': '"production"',
    __VUE_OPTIONS_API__: 'true',
    __VUE_PROD_DEVTOOLS__: 'false',
    __VUE_PROD_HYDRATION_MISMATCH_DETAILS__: 'false',
  },
  plugins: [errorViewAsText],
});
if (patched !== 1) {
  throw new Error(`pev2's error view: the patch ran on ${patched} files, want 1 - pev2's dist was not loaded from where it was read`);
}
for (const [from, to] of [
  ['node_modules/pev2/dist/pev2.css', 'pev2.css'],
  ['node_modules/bootstrap/dist/css/bootstrap.min.css', 'bootstrap.min.css'],
  ['node_modules/@fortawesome/fontawesome-svg-core/styles.css', 'fontawesome.css'],
]) {
  await copyFile(from, `${out}/${to}`);
}
