export function usesInlineAdminCommands(imageDigest: string | undefined): boolean {
  if (!imageDigest || !/^sha256:[0-9a-f]{64}$/.test(imageDigest)) {
    throw new Error('E2E_DISCORD_DEPLOYED_IMAGE_DIGEST must identify the measured running bot image');
  }
  // shortcut: only this preserved production image predates /qurl-admin; remove after its explicit bot upgrade.
  return imageDigest === 'sha256:f6b2b25eca46b5be7501980cab5461e60a6c236682ff1b26ed9dbdf6ea3d5437';
}
