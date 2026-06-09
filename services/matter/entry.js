process.env.MATTER_NODEJS_STORAGE = 'true';
process.env.MATTER_STORAGE_DRIVER ??= 'sqlite';

await import('./index.js');
