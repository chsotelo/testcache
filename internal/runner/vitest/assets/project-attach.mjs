// Instruments a Vitest project that was given as a path or glob. Vitest loads its config
// itself, so tc's plugins cannot be listed there: they are added to the project's Vite server
// once Vitest has created it and before it transforms anything.
import { addTransformPlugins, hasPlugin, projectPluginsOf, serverEnvironments } from './vitest-main.mjs';

const UNATTACHED = "tc could not attach its analysis to this project's Vite server";

export function hasTcPlugins(project) {
  return hasPlugin(project, 'testcache:projects');
}

// attachProjectPlugins returns why the project cannot be cached, or '' when it can.
export function attachProjectPlugins(project, { analysis, trackJson, mainHooks }) {
  try {
    const server = project.vite;
    const own = projectPluginsOf(server);
    mainHooks?.wrapSetupHooks(own);
    analysis.early.configResolved(server.config);
    analysis.late.configResolved(server.config);
    const environments = serverEnvironments(server);
    for (const environment of environments) {
      if (!addTransformPlugins(environment, { ...analysis, trackJson })) return `${UNATTACHED} (capability: plugin-container)`;
      mainHooks?.wrapPlugins(environment.plugins);
    }
    return environments.length > 0 ? '' : UNATTACHED;
  } catch (err) {
    return `${UNATTACHED}: ${String(err?.message || err)}`;
  }
}
