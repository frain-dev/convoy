import { FormBuilder, Validators } from '@angular/forms';
import { SetupProjectComponent } from './setup-project.component';
import type { ENDPOINT } from 'src/app/models/endpoint.model';

describe('SetupProjectComponent endpoint subscription', () => {
	const first = { uid: 'first', name: 'First' } as ENDPOINT;
	const second = { uid: 'second', name: 'Second' } as ENDPOINT;
	const fb = new FormBuilder();
	let component: SetupProjectComponent;
	let endpointForm: any;
	let subscription: any;

	beforeEach(() => {
		component = new SetupProjectComponent({} as any, {} as any, {} as any, { snapshot: { params: { id: 'project' } } } as any, {} as any, fb);
		component.endpoints = [first];
		component.selectedEndpointId = first.uid;
		subscription = {
			subscriptionForm: fb.group({
				name: ['', Validators.required],
				endpoint_id: [first.uid, Validators.required],
				source_id: [''],
				filter_config: fb.group({ event_types: [['*']] })
			}),
			runSubscriptionValidation: async () => {},
			createdSubscription: false,
			saveSubscription: jasmine.createSpy().and.callFake(async () => { subscription.createdSubscription = true; })
		};
		component.createSubscriptionForm = subscription;
		endpointForm = {
			addNewEndpointForm: fb.group({ name: ['Second', Validators.required] }),
			saveEndpoint: jasmine.createSpy().and.callFake(async () => {
				component.onCreateEndpoint(second);
				endpointForm.addNewEndpointForm.reset();
			})
		};
		component.createEndpointForm = endpointForm;
	});

	it('subscribes the new endpoint instead of the preselected existing endpoint', async () => {
		await component.saveProjectConfig();
		expect(subscription.subscriptionForm.value.endpoint_id).toBe(second.uid);
		expect(subscription.saveSubscription).toHaveBeenCalledOnceWith(true);
	});

	it('keeps explicit reuse working', async () => {
		component.useExistingEndpoint = true;
		await component.saveProjectConfig();
		expect(endpointForm.saveEndpoint).not.toHaveBeenCalled();
		expect(subscription.subscriptionForm.value.endpoint_id).toBe(first.uid);
		expect(subscription.saveSubscription).toHaveBeenCalledOnceWith(true);
	});

	it('does not subscribe the old endpoint if creation fails', async () => {
		endpointForm.saveEndpoint.and.resolveTo(undefined);
		await component.saveProjectConfig();
		expect(subscription.saveSubscription).not.toHaveBeenCalled();
		expect(component.setupError).toContain('Could not create the endpoint');
	});

	it('allows retrying the subscription without recreating the new endpoint', async () => {
		subscription.saveSubscription.and.resolveTo(undefined);
		await component.saveProjectConfig();
		expect(component.setupError).toContain('could not create its subscription');
		expect(component.canSave).toBeTrue();
		await component.saveProjectConfig();
		expect(endpointForm.saveEndpoint).toHaveBeenCalledTimes(1);
		expect(subscription.saveSubscription).toHaveBeenCalledTimes(2);
		expect(subscription.subscriptionForm.value.endpoint_id).toBe(second.uid);
	});
});
