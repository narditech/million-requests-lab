// The lab on Azure. Everything is in one resource group, so that deleting the
// group deletes all of it. lab.sh deploys this twice: first without images, to
// have a registry to push to, and then with them.
targetScope = 'resourceGroup'

param location string = resourceGroup().location

@description('Suffix that makes the public names unique.')
@minLength(8)
@maxLength(8)
param suffix string

@description('Image with /api and /worker. Empty in the first deployment.')
param appImage string = ''

@description('Image with the load generator, verify and the queue contract test.')
param generatorImage string = ''

@secure()
@description('The API refuses calls without this token.')
param apiToken string = ''

@description('Ceilings. With the generator they add up to 9.5 vCPUs.')
@minValue(1)
@maxValue(10)
param apiMaxReplicas int = 10
@minValue(1)
@maxValue(5)
param workerMaxReplicas int = 5

@description('1 keeps one warm copy. 0 lets the app stop, to measure a cold start.')
@minValue(0)
@maxValue(1)
param minReplicas int = 1

@description('Basic is shared and takes about 500 events per second in and out. Premium is one reserved unit, paid by the hour.')
@allowed(['Basic', 'Premium'])
param busTier string = 'Basic'

var project = 'million-requests-lab'
var tags = { Project: project }
var deployApps = !empty(appImage) && !empty(generatorImage)

// One identity for the lab. It pulls images, uses the queues and writes rows.
// There is no password or connection string for the queue or for the database.
resource identity 'Microsoft.ManagedIdentity/userAssignedIdentities@2023-01-31' = {
  name: '${project}-id'
  location: location
  tags: tags
}

resource registry 'Microsoft.ContainerRegistry/registries@2023-07-01' = {
  name: 'mrl${suffix}'
  location: location
  tags: tags
  sku: { name: 'Basic' }
  properties: { adminUserEnabled: false }
}

resource bus 'Microsoft.ServiceBus/namespaces@2022-10-01-preview' = {
  name: 'mrl-${suffix}'
  location: location
  tags: tags
  sku: busTier == 'Premium' ? { name: 'Premium', tier: 'Premium', capacity: 1 } : { name: 'Basic', tier: 'Basic' }
  properties: { disableLocalAuth: true, minimumTlsVersion: '1.2' }
}

resource events 'Microsoft.ServiceBus/namespaces/queues@2022-10-01-preview' = {
  parent: bus
  name: 'events'
  properties: { lockDuration: 'PT1M', maxDeliveryCount: 10, maxSizeInMegabytes: 5120 }
}

// Empty queue for internal/contract, with the shortest lease that Azure takes.
resource contract 'Microsoft.ServiceBus/namespaces/queues@2022-10-01-preview' = {
  parent: bus
  name: 'contract'
  properties: { lockDuration: 'PT5S', maxDeliveryCount: 10 }
}

resource cosmos 'Microsoft.DocumentDB/databaseAccounts@2024-05-15' = {
  name: 'mrl-${suffix}'
  location: location
  tags: tags
  kind: 'GlobalDocumentDB'
  properties: {
    databaseAccountOfferType: 'Standard'
    capabilities: [{ name: 'EnableServerless' }]
    locations: [{ locationName: location, failoverPriority: 0, isZoneRedundant: false }]
    consistencyPolicy: { defaultConsistencyLevel: 'Session' }
    disableLocalAuth: true
    minimalTlsVersion: 'Tls12'
  }

  resource database 'sqlDatabases' = {
    name: 'lab'
    properties: { resource: { id: 'lab' } }

    resource rows 'containers' = {
      name: 'events'
      properties: {
        resource: {
          id: 'events'
          partitionKey: { paths: ['/id'], kind: 'Hash' }
          // Only the id is indexed, as in the other databases of the lab.
          indexingPolicy: { indexingMode: 'consistent', automatic: true, includedPaths: [], excludedPaths: [{ path: '/*' }] }
        }
      }
    }
  }

  // Built-in data contributor: reads and writes rows, and cannot change the account.
  resource access 'sqlRoleAssignments' = {
    name: guid(cosmos.id, identity.id, 'data')
    properties: {
      principalId: identity.properties.principalId
      roleDefinitionId: '${cosmos.id}/sqlRoleDefinitions/00000000-0000-0000-0000-000000000002'
      scope: cosmos.id
    }
  }
}

// Results only. The file share is mounted with the account key, which is the only
// way that Container Apps offers.
resource storage 'Microsoft.Storage/storageAccounts@2023-05-01' = {
  name: 'mrl${suffix}'
  location: location
  tags: tags
  kind: 'StorageV2'
  sku: { name: 'Standard_LRS' }
  properties: { allowBlobPublicAccess: false, minimumTlsVersion: 'TLS1_2', supportsHttpsTrafficOnly: true }

  resource files 'fileServices' = {
    name: 'default'
    properties: { shareDeleteRetentionPolicy: { enabled: false } }

    resource results 'shares' = {
      name: 'results'
      properties: { shareQuota: 5 }
    }
  }
}

var acrPull = '7f951dda-4ed3-4680-a7ca-43fe172d538d'
var serviceBusDataOwner = '090c5cfd-751d-490a-894a-3ce6f1109419'

resource pull 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  name: guid(registry.id, identity.id, acrPull)
  scope: registry
  properties: {
    principalId: identity.properties.principalId
    principalType: 'ServicePrincipal'
    roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', acrPull)
  }
}

// Owner and not only sender and receiver, because the scaler reads the length of
// the queue.
resource useBus 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  name: guid(bus.id, identity.id, serviceBusDataOwner)
  scope: bus
  properties: {
    principalId: identity.properties.principalId
    principalType: 'ServicePrincipal'
    roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', serviceBusDataOwner)
  }
}

// No log workspace: the programs log a line every few seconds, "az containerapp
// logs show" reads it live, and the generator saves its own log with the results.
resource environment 'Microsoft.App/managedEnvironments@2026-07-01' = {
  name: project
  location: location
  tags: tags
  properties: {
    environmentMode: 'WorkloadProfiles'
    zoneRedundant: false
    workloadProfiles: [{ name: 'Consumption', workloadProfileType: 'Consumption' }]
  }

  resource results 'storages' = {
    name: 'results'
    properties: {
      azureFile: {
        accountName: storage.name
        accountKey: storage.listKeys().keys[0].value
        shareName: storage::files::results.name
        accessMode: 'ReadWrite'
      }
    }
  }
}

var identities = { type: 'UserAssigned', userAssignedIdentities: { '${identity.id}': {} } }
var registries = [{ server: registry.properties.loginServer, identity: identity.id }]
var settings = [
  { name: 'AZURE_CLIENT_ID', value: identity.properties.clientId }
  { name: 'AZURE_TOKEN_CREDENTIALS', value: 'ManagedIdentityCredential' }
  { name: 'SERVICEBUS_NAMESPACE', value: '${bus.name}.servicebus.windows.net' }
  { name: 'SERVICEBUS_QUEUE', value: events.name }
  { name: 'COSMOS_ENDPOINT', value: cosmos.properties.documentEndpoint }
]

resource api 'Microsoft.App/containerApps@2025-01-01' = if (deployApps) {
  name: '${project}-api'
  location: location
  tags: tags
  identity: identities
  dependsOn: [pull, useBus]
  properties: {
    environmentId: environment.id
    workloadProfileName: 'Consumption'
    configuration: {
      activeRevisionsMode: 'Single'
      ingress: { external: true, targetPort: 8080, transport: 'http', allowInsecure: false }
      registries: registries
      secrets: [{ name: 'api-token', value: apiToken }]
    }
    template: {
      containers: [
        {
          name: 'api'
          image: appImage
          command: ['/api']
          resources: { cpu: json('0.5'), memory: '1Gi' }
          env: concat(settings, [{ name: 'API_TOKEN', secretRef: 'api-token' }])
        }
      ]
      scale: {
        minReplicas: minReplicas
        maxReplicas: apiMaxReplicas
        rules: [{ name: 'http', http: { metadata: { concurrentRequests: '50' } } }]
      }
    }
  }
}

resource worker 'Microsoft.App/containerApps@2025-01-01' = if (deployApps) {
  name: '${project}-worker'
  location: location
  tags: tags
  identity: identities
  dependsOn: [pull, useBus, cosmos::access, cosmos::database::rows]
  properties: {
    environmentId: environment.id
    workloadProfileName: 'Consumption'
    configuration: { activeRevisionsMode: 'Single', registries: registries }
    template: {
      terminationGracePeriodSeconds: 60
      containers: [
        {
          name: 'worker'
          image: appImage
          command: ['/worker']
          resources: { cpu: json('0.5'), memory: '1Gi' }
          env: concat(settings, [{ name: 'PARALLEL', value: '4' }, { name: 'BATCH', value: '25' }])
        }
      ]
      scale: {
        minReplicas: minReplicas
        maxReplicas: workerMaxReplicas
        rules: [
          {
            name: 'queue'
            custom: {
              type: 'azure-servicebus'
              identity: identity.id
              metadata: { namespace: bus.name, queueName: events.name, messageCount: '500' }
            }
          }
        ]
      }
    }
  }
}

// The generator is a job and not a machine: it costs nothing after it ends, and
// a run stops by itself after 3 hours.
resource generator 'Microsoft.App/jobs@2025-01-01' = if (deployApps) {
  name: 'mrl-generator'
  location: location
  tags: tags
  identity: identities
  dependsOn: [pull, useBus, cosmos::access, cosmos::database::rows]
  properties: {
    environmentId: environment.id
    workloadProfileName: 'Consumption'
    configuration: {
      triggerType: 'Manual'
      manualTriggerConfig: { parallelism: 1, replicaCompletionCount: 1 }
      replicaTimeout: 10800
      replicaRetryLimit: 0
      registries: registries
      secrets: [{ name: 'api-token', value: apiToken }]
    }
    template: {
      containers: [
        {
          name: 'generator'
          image: generatorImage
          command: ['/bin/bash', '/lab/generator.sh']
          resources: { cpu: json('2'), memory: '4Gi' }
          env: concat(settings, [
            { name: 'API_TOKEN', secretRef: 'api-token' }
            { name: 'API_URL', value: 'https://${api!.properties.configuration.ingress.fqdn}' }
            { name: 'CONTRACT_QUEUE', value: contract.name }
            { name: 'RUN', value: 'contract' }
            { name: 'REQUESTS', value: '0' }
            { name: 'RATE', value: '0' }
          ])
          volumeMounts: [{ volumeName: 'results', mountPath: '/results' }]
        }
      ]
      volumes: [{ name: 'results', storageType: 'AzureFile', storageName: environment::results.name }]
    }
  }
}

output registryName string = registry.name
output registryServer string = registry.properties.loginServer
output apiUrl string = deployApps ? 'https://${api!.properties.configuration.ingress.fqdn}' : ''
output storageName string = storage.name
output busName string = bus.name
output cosmosName string = cosmos.name
